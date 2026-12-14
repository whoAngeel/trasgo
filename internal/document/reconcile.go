package document

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"github.com/whoAngeel/worker/internal/storage/objectstore"
)

const (
	// DefaultReconcileInterval is the pause between reconciliation passes.
	DefaultReconcileInterval = 30 * time.Second
	// DefaultReconcileMinAge is how long a document remains uploading before
	// reconciliation considers it stale.
	DefaultReconcileMinAge = 5 * time.Minute
	// DefaultReconcileBatchSize is the maximum number of documents listed in
	// one reconciliation pass.
	DefaultReconcileBatchSize = 10
	// DefaultReconcileObjectTimeout bounds the object store operations for a
	// single candidate.
	DefaultReconcileObjectTimeout = 30 * time.Second
)

// Cursor is the position after which the next reconciliation listing starts.
// A zero Cursor starts from the beginning.
type Cursor struct {
	CreatedAt time.Time
	ID        string
}

// ReconcileRepository is the metadata access required by the reconciler.
// Each method is a single statement: no transaction spans an object store
// call.
type ReconcileRepository interface {
	ListStaleUploading(ctx context.Context, createdBefore time.Time, after Cursor, limit int) ([]Document, error)
	FinishObserved(ctx context.Context, id string, observedUpdatedAt time.Time, state State, reason string, at time.Time) (bool, error)
}

// ReconcileConfig configures the document reconciler. Zero values are
// replaced by the DefaultReconcile* values.
type ReconcileConfig struct {
	Interval      time.Duration
	MinAge        time.Duration
	BatchSize     int
	ObjectTimeout time.Duration
}

// DefaultReconcileConfig returns the default reconciler configuration.
func DefaultReconcileConfig() ReconcileConfig {
	return ReconcileConfig{
		Interval:      DefaultReconcileInterval,
		MinAge:        DefaultReconcileMinAge,
		BatchSize:     DefaultReconcileBatchSize,
		ObjectTimeout: DefaultReconcileObjectTimeout,
	}
}

func (c *ReconcileConfig) applyDefaults() {
	if c.Interval == 0 {
		c.Interval = DefaultReconcileInterval
	}
	if c.MinAge == 0 {
		c.MinAge = DefaultReconcileMinAge
	}
	if c.BatchSize == 0 {
		c.BatchSize = DefaultReconcileBatchSize
	}
	if c.ObjectTimeout == 0 {
		c.ObjectTimeout = DefaultReconcileObjectTimeout
	}
}

// Validate rejects non-positive values and a MinAge that does not exceed the
// maximum lifetime of an active upload (PutTimeout plus FinalizeTimeout).
func (c ReconcileConfig) Validate() error {
	if c.Interval <= 0 {
		return errors.New("document reconcile: interval must be positive")
	}
	if c.MinAge <= 0 {
		return errors.New("document reconcile: min age must be positive")
	}
	if c.BatchSize <= 0 {
		return errors.New("document reconcile: batch size must be positive")
	}
	if c.ObjectTimeout <= 0 {
		return errors.New("document reconcile: object timeout must be positive")
	}
	if window := UploadWindow(); c.MinAge <= window {
		return fmt.Errorf("document reconcile: min age %s must exceed upload window %s", c.MinAge, window)
	}
	return nil
}

// Summary reports the outcomes of one reconciliation pass.
type Summary struct {
	Examined int
	Ready    int
	Failed   int
	Pending  int
	Skipped  int
}

// Reconciler resolves documents left in uploading by comparing the stored
// object with the recorded size and SHA-256.
type Reconciler struct {
	repo   ReconcileRepository
	store  objectstore.Store
	config ReconcileConfig

	// cursor is kept in memory and advanced round-robin so a persistently
	// failing document is visited at most once per full pass.
	cursor Cursor
	now    func() time.Time
}

// NewReconciler validates the configuration and builds a reconciler.
func NewReconciler(repo ReconcileRepository, store objectstore.Store, cfg ReconcileConfig) (*Reconciler, error) {
	if repo == nil {
		return nil, errors.New("document reconcile: repository is required")
	}
	if store == nil {
		return nil, errors.New("document reconcile: object store is required")
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Reconciler{
		repo:   repo,
		store:  store,
		config: cfg,
		now:    time.Now,
	}, nil
}

// SetNow replaces the clock used by the reconciler; nil restores time.Now.
func (r *Reconciler) SetNow(now func() time.Time) {
	if now == nil {
		now = time.Now
	}
	r.now = now
}

// Run reconciles stale documents on a ticker until ctx is done. Passes run
// sequentially.
func (r *Reconciler) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.config.Interval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return nil
		}
		if _, err := r.RunOnce(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			log.Printf("document reconcile: pass failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// RunOnce performs one reconciliation pass over at most BatchSize stale
// documents.
//
// Starvation strategy: the in-memory cursor advances to the last listed
// document. When a run returns fewer than BatchSize documents, the cursor
// resets to zero so the next run starts from the beginning. A persistently
// failing document is therefore visited at most once per full pass.
func (r *Reconciler) RunOnce(ctx context.Context) (Summary, error) {
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	now := r.now().UTC().Truncate(time.Millisecond)
	createdBefore := now.Add(-r.config.MinAge)
	docs, err := r.repo.ListStaleUploading(ctx, createdBefore, r.cursor, r.config.BatchSize)
	if err != nil {
		if ctx.Err() != nil {
			return Summary{}, ctx.Err()
		}
		return Summary{}, fmt.Errorf("document reconcile: list stale uploading: %w", err)
	}
	if len(docs) < r.config.BatchSize {
		r.cursor = Cursor{}
	} else {
		last := docs[len(docs)-1]
		r.cursor = Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}

	var summary Summary
	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		summary.Examined++
		switch r.reconcileOne(ctx, doc) {
		case outcomeReady:
			summary.Ready++
		case outcomeFailed:
			summary.Failed++
		case outcomePending:
			summary.Pending++
		case outcomeSkipped:
			summary.Skipped++
		case outcomeStop:
			return summary, ctx.Err()
		}
	}
	return summary, nil
}

type outcome int

const (
	outcomePending outcome = iota
	outcomeReady
	outcomeFailed
	outcomeSkipped
	outcomeStop
)

func (r *Reconciler) reconcileOne(ctx context.Context, doc Document) outcome {
	objectCtx, cancel := context.WithTimeout(ctx, r.config.ObjectTimeout)
	defer cancel()

	body, info, err := r.store.Get(objectCtx, doc.ObjectKey)
	if err != nil {
		if ctx.Err() != nil {
			return outcomeStop
		}
		if errors.Is(err, objectstore.ErrKeyAbsent) {
			return r.finish(ctx, doc, StateFailed, "stored object is missing")
		}
		// Network errors, access errors, a missing bucket, a plain
		// ErrObjectNotFound (HEAD 404 or bare 404) and the object timeout
		// leave the document uploading for another pass.
		log.Printf("document reconcile: outcome=uploading id=%s key=%s error=%v", doc.ID, doc.ObjectKey, err)
		return outcomePending
	}
	defer func() { _ = body.Close() }()

	hash := sha256.New()
	n, readErr := io.Copy(hash, io.LimitReader(body, doc.Size+1))
	if readErr != nil {
		if ctx.Err() != nil {
			return outcomeStop
		}
		log.Printf("document reconcile: outcome=uploading id=%s key=%s error=%v", doc.ID, doc.ObjectKey, readErr)
		return outcomePending
	}
	if ctx.Err() != nil {
		return outcomeStop
	}

	if info.Size != doc.Size || n != doc.Size || hex.EncodeToString(hash.Sum(nil)) != doc.SHA256 {
		return r.finish(ctx, doc, StateFailed, "stored object does not match")
	}
	return r.finish(ctx, doc, StateReady, "")
}

func (r *Reconciler) finish(ctx context.Context, doc Document, state State, reason string) outcome {
	at := r.now().UTC().Truncate(time.Millisecond)
	changed, err := r.repo.FinishObserved(ctx, doc.ID, doc.UpdatedAt, state, reason, at)
	if err != nil {
		if ctx.Err() != nil {
			return outcomeStop
		}
		log.Printf("document reconcile: outcome=uploading id=%s key=%s error=%v", doc.ID, doc.ObjectKey, err)
		return outcomePending
	}
	if !changed {
		log.Printf("document reconcile: outcome=changed concurrently id=%s key=%s", doc.ID, doc.ObjectKey)
		return outcomeSkipped
	}
	log.Printf("document reconcile: id=%s key=%s outcome=%s", doc.ID, doc.ObjectKey, state)
	if state == StateReady {
		return outcomeReady
	}
	return outcomeFailed
}
