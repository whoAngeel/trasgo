package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/document"
)

const (
	// maxUploadBodyBytes bounds the whole multipart body, independently of
	// the per-file limit enforced by document.Service: it leaves room for
	// the multipart framing and small extra fields.
	maxUploadBodyBytes = 11 << 20
	// uploadDeadline replaces the server-wide read and write timeouts for
	// an upload request only: reading 10 MiB and storing it can take longer
	// than the defaults meant for small JSON requests.
	uploadDeadline = 2 * time.Minute
)

// WithDocuments enables the document endpoints. Without it, or with a
// service that has no object store, uploads answer 503.
func WithDocuments(service *document.Service) Option {
	return func(a *API) { a.documents = service }
}

var errStorageNotConfigured = gin.H{"error": "document storage is not configured"}

// errMalformedMultipart marks a multipart framing error outside the file.
var errMalformedMultipart = errors.New("malformed multipart body")

func (a *API) createDocument(c *gin.Context) {
	if a.documents == nil || !a.documents.StorageConfigured() {
		c.JSON(http.StatusServiceUnavailable, errStorageNotConfigured)
		return
	}

	// Not supported by every ResponseWriter (e.g. httptest): the
	// server-wide timeouts then stay in force.
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetReadDeadline(time.Now().Add(uploadDeadline))
	_ = controller.SetWriteDeadline(time.Now().Add(uploadDeadline))

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxUploadBodyBytes)
	reader, err := c.Request.MultipartReader()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "expected a multipart/form-data body"})
		return
	}

	for {
		part, err := reader.NextPart()
		if err != nil {
			if errors.Is(err, io.EOF) {
				c.JSON(http.StatusBadRequest, gin.H{"error": `missing "file" field`})
				return
			}
			writeDocumentError(c, document.Document{}, fmt.Errorf("%w: %w", errMalformedMultipart, err))
			return
		}
		if part.FormName() != "file" {
			continue // NextPart discards the unread part.
		}

		doc, err := a.documents.Upload(c.Request.Context(), part.FileName(), part)
		if err != nil {
			writeDocumentError(c, doc, err)
			return
		}
		log.Printf("document stored: id=%s type=%s size=%d", doc.ID, doc.ContentType, doc.Size)
		c.Header("Location", "/api/v1/documents/"+doc.ID)
		c.JSON(http.StatusCreated, toDocumentResponse(doc))
		return
	}
}

func (a *API) getDocument(c *gin.Context) {
	if a.documents == nil {
		c.JSON(http.StatusServiceUnavailable, errStorageNotConfigured)
		return
	}
	doc, err := a.documents.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeDocumentError(c, doc, err)
		return
	}
	if isReadOnlyRequest(c) {
		c.JSON(http.StatusOK, toMonitorDocumentResponse(doc))
		return
	}
	c.JSON(http.StatusOK, toDocumentResponse(doc))
}

// writeDocumentError maps errors to fixed public messages: storage and
// SQLite details only reach the logs.
func writeDocumentError(c *gin.Context, doc document.Document, err error) {
	var sizeErr *http.MaxBytesError
	status, body := http.StatusInternalServerError, gin.H{"error": "internal error"}

	switch {
	case errors.Is(err, document.ErrNotFound):
		status, body = http.StatusNotFound, gin.H{"error": "document not found"}
	case errors.As(err, &sizeErr):
		status, body = http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"}
	case errors.Is(err, document.ErrTooLarge):
		status, body = http.StatusRequestEntityTooLarge, gin.H{"error": "file too large"}
	case errors.Is(err, document.ErrUnsupportedFormat):
		status, body = http.StatusUnsupportedMediaType, gin.H{"error": "unsupported format: only PNG and JPEG are accepted"}
	case errors.Is(err, document.ErrCorruptImage):
		status, body = http.StatusUnprocessableEntity, gin.H{"error": "image cannot be decoded"}
	case errors.Is(err, document.ErrDimensions):
		limits := document.DefaultLimits
		status, body = http.StatusUnprocessableEntity, gin.H{"error": fmt.Sprintf(
			"image dimensions out of range: each side %d-%d px, at most %d pixels",
			limits.MinSide, limits.MaxSide, limits.MaxPixels)}
	case errors.Is(err, document.ErrUploadFailed):
		status, body = http.StatusBadGateway, gin.H{"error": "document upload failed"}
	case errors.Is(err, document.ErrUploadUncertain) && errors.Is(err, document.ErrPersistence):
		status, body = http.StatusInternalServerError, gin.H{"error": "document state could not be saved"}
	case errors.Is(err, document.ErrUploadUncertain):
		status, body = http.StatusBadGateway, gin.H{"error": "document upload outcome unknown"}
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, os.ErrDeadlineExceeded):
		status, body = http.StatusRequestTimeout, gin.H{"error": "request canceled or timed out"}
	case errors.Is(err, document.ErrPersistence):
		status, body = http.StatusInternalServerError, gin.H{"error": "document metadata could not be saved"}
	case errors.Is(err, document.ErrStorageUnavailable):
		status, body = http.StatusServiceUnavailable, gin.H{"error": "document storage is not configured"}
	case errors.Is(err, document.ErrUnreadableBody), errors.Is(err, errMalformedMultipart):
		status, body = http.StatusBadRequest, gin.H{"error": "malformed multipart body"}
	}
	if doc.ID != "" {
		body["id"] = doc.ID
	}
	if status >= 500 {
		log.Printf("document request failed: status=%d id=%s: %v", status, doc.ID, err)
	}
	c.JSON(status, body)
}

type DocumentResponse struct {
	ID           string    `json:"id"`
	OriginalName string    `json:"original_name"`
	ContentType  string    `json:"content_type"`
	SizeBytes    int64     `json:"size_bytes"`
	SHA256       string    `json:"sha256"`
	Width        int       `json:"width"`
	Height       int       `json:"height"`
	State        string    `json:"state"`
	Error        string    `json:"error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// toDocumentResponse leaves out the object key: storage layout is internal.
func toDocumentResponse(d document.Document) DocumentResponse {
	return DocumentResponse{
		ID: d.ID, OriginalName: d.OriginalName, ContentType: d.ContentType,
		SizeBytes: d.Size, SHA256: d.SHA256, Width: d.Width, Height: d.Height,
		State: string(d.State), Error: d.Error, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}

// MonitorDocumentResponse is the safe read-only projection of document
// metadata. It omits the original filename, digest and error text; the
// document content and storage key were never exposed.
type MonitorDocumentResponse struct {
	ID          string    `json:"id"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	State       string    `json:"state"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func toMonitorDocumentResponse(d document.Document) MonitorDocumentResponse {
	return MonitorDocumentResponse{
		ID: d.ID, ContentType: d.ContentType, SizeBytes: d.Size,
		Width: d.Width, Height: d.Height, State: string(d.State),
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}
