package job

import (
	"context"
	"errors"
	"log"
	"time"
)

// RunLeaseReaper recupera periódicamente los jobs con lease expirado.
func RunLeaseReaper(
	ctx context.Context,
	repository Repository,
	interval time.Duration,
	maxAttempts uint64,
) error {
	if interval <= 0 || maxAttempts == 0 {
		return errors.New("invalid reaper configuration")
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			recovered, err := repository.ReapExpiredLeases(
				ctx,
				maxAttempts,
			)
			if err != nil {
				log.Printf("lease reaper: %v", err)
				continue
			}

			for _, j := range recovered {
				log.Printf(
					"Lease expired: job=%s attempt=%d state =%s",
					j.ID,
					j.Attempt,
					j.State,
				)
			}
		}
	}
}
