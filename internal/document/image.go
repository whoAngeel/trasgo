package document

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
)

// Limits bound what an upload may contain. They keep the coordinator and the
// OCR runtime within known sizes; they do not guarantee that inference of
// an accepted image fits in GPU memory.
type Limits struct {
	MaxBytes  int64
	MinSide   int
	MaxSide   int
	MaxPixels int
}

// DefaultLimits match the PaddleOCR runtime limits.
var DefaultLimits = Limits{
	MaxBytes:  10 << 20,
	MinSide:   64,
	MaxSide:   4096,
	MaxPixels: 12_000_000,
}

const (
	ContentTypePNG  = "image/png"
	ContentTypeJPEG = "image/jpeg"
)

var (
	ErrTooLarge          = errors.New("file too large")
	ErrUnsupportedFormat = errors.New("unsupported format: only PNG and JPEG are accepted")
	ErrCorruptImage      = errors.New("image cannot be decoded")
	ErrDimensions        = errors.New("image dimensions out of range")
	// ErrUnreadableBody: the upload stream failed before its end (client
	// disconnect, malformed framing, body limit). The cause is wrapped.
	ErrUnreadableBody = errors.New("upload could not be read")
)

var (
	pngMagic  = []byte("\x89PNG\r\n\x1a\n")
	jpegMagic = []byte{0xFF, 0xD8, 0xFF}
)

// spooled is an upload written to a private temporary file.
type spooled struct {
	file   *os.File
	size   int64
	sha256 string
}

// spool copies src into a new temporary file in dir (mode 0600), hashing it
// on the way and failing with ErrTooLarge past maxBytes. The size and digest
// come from the bytes actually read, never from the client. On error the
// file is already removed; on success the caller must call cleanup.
func spool(ctx context.Context, dir string, src io.Reader, maxBytes int64) (*spooled, error) {
	file, err := os.CreateTemp(dir, "document-upload-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary file: %w", err)
	}
	result := &spooled{file: file}

	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(contextReader{ctx, src}, maxBytes+1))
	switch {
	case err != nil:
		result.cleanup()
		return nil, fmt.Errorf("%w: %w", ErrUnreadableBody, err)
	case n > maxBytes:
		result.cleanup()
		return nil, ErrTooLarge
	}
	result.size = n
	result.sha256 = hex.EncodeToString(hash.Sum(nil))
	return result, nil
}

// cleanup closes and removes the temporary file. It is safe to call twice.
func (s *spooled) cleanup() {
	_ = s.file.Close()
	_ = os.Remove(s.file.Name())
}

// rewind positions the file at its start.
func (s *spooled) rewind() error {
	_, err := s.file.Seek(0, io.SeekStart)
	return err
}

// contextReader stops reading once ctx is done.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

type imageInfo struct {
	contentType   string
	width, height int
}

// inspect detects the format from the content (magic bytes, not the file
// name or the client MIME type), checks the declared dimensions against
// limits and then decodes the whole image, so a truncated or corrupt file is
// rejected. The full decode runs only after the dimensions are checked,
// which bounds its memory.
func inspect(file *os.File, limits Limits) (imageInfo, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return imageInfo{}, err
	}
	head := make([]byte, len(pngMagic))
	n, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return imageInfo{}, fmt.Errorf("read header: %w", err)
	}
	head = head[:n]

	var (
		info         imageInfo
		decodeConfig func(io.Reader) (image.Config, error)
		decode       func(io.Reader) (image.Image, error)
	)
	switch {
	case bytes.HasPrefix(head, pngMagic):
		info.contentType, decodeConfig, decode = ContentTypePNG, png.DecodeConfig, png.Decode
	case bytes.HasPrefix(head, jpegMagic):
		info.contentType, decodeConfig, decode = ContentTypeJPEG, jpeg.DecodeConfig, func(r io.Reader) (image.Image, error) { return jpeg.Decode(r) }
	default:
		return imageInfo{}, ErrUnsupportedFormat
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return imageInfo{}, err
	}
	config, err := decodeConfig(file)
	if err != nil {
		return imageInfo{}, fmt.Errorf("%w: %w", ErrCorruptImage, err)
	}
	info.width, info.height = config.Width, config.Height
	if info.width < limits.MinSide || info.height < limits.MinSide ||
		info.width > limits.MaxSide || info.height > limits.MaxSide ||
		info.width*info.height > limits.MaxPixels {
		return imageInfo{}, fmt.Errorf("%w: %dx%d (each side %d-%d px, at most %d pixels)",
			ErrDimensions, info.width, info.height, limits.MinSide, limits.MaxSide, limits.MaxPixels)
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return imageInfo{}, err
	}
	if _, err := decode(file); err != nil {
		return imageInfo{}, fmt.Errorf("%w: %w", ErrCorruptImage, err)
	}
	return info, nil
}
