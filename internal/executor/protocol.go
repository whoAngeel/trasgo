package executor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// IPC protocol between the Go worker and the Python runtime, version 1.
// The Python side is runtime/python/worker_runtime/runner.py.
//
// One process handles exactly one request. stdin carries one JSON Request
// followed by EOF; stdout carries exactly one JSON Response; stderr carries
// logs only. A successful response exits 0 and an error response exits 1.
//
// Known limits of the encoding/json based decoding, accepted for v1:
//   - an explicit null is indistinguishable from an absent field for
//     pointer fields ("result": null is treated as missing);
//   - duplicate keys are not rejected: the last occurrence wins, as in
//     Python's json module.
const ProtocolVersion = 1

var (
	// ErrInvalidRequest reports a task that cannot be encoded as a request.
	ErrInvalidRequest = errors.New("invalid python runtime request")
	// ErrProtocol reports a response that violates the protocol: malformed
	// JSON, extra data, an incompatible version, missing fields, an
	// inconsistent result/error combination, or an exit code that does not
	// match the response.
	ErrProtocol = errors.New("python runtime protocol violation")
)

type Request struct {
	Version   int    `json:"version"`
	JobID     string `json:"job_id"`
	Operation string `json:"operation"`
	Input     string `json:"input"`
}

// NewRequest maps a task onto a protocol request.
func NewRequest(task Task) (Request, error) {
	if task.ID == "" {
		return Request{}, fmt.Errorf("%w: job_id is required", ErrInvalidRequest)
	}
	if task.Type == "" {
		return Request{}, fmt.Errorf("%w: operation is required", ErrInvalidRequest)
	}
	return Request{
		Version:   ProtocolVersion,
		JobID:     task.ID,
		Operation: task.Type,
		Input:     task.Input,
	}, nil
}

// Response fields are pointers so that absent fields can be told apart from
// zero values during validation.
type Response struct {
	Version *int           `json:"version"`
	OK      *bool          `json:"ok"`
	Result  *string        `json:"result,omitempty"`
	Error   *ResponseError `json:"error,omitempty"`
}

type ResponseError struct {
	Code    *string `json:"code"`
	Message *string `json:"message"`
}

// DecodeResponse parses exactly one JSON response and validates it. Unknown
// fields and any data after the object are protocol violations; trailing
// whitespace is allowed.
func DecodeResponse(data []byte) (Response, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var response Response
	if err := decoder.Decode(&response); err != nil {
		return Response{}, fmt.Errorf("%w: invalid JSON response: %v", ErrProtocol, err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Response{}, fmt.Errorf("%w: unexpected data after response", ErrProtocol)
	}
	if err := response.validate(); err != nil {
		return Response{}, err
	}
	return response, nil
}

func (r Response) validate() error {
	switch {
	case r.Version == nil:
		return fmt.Errorf("%w: missing version", ErrProtocol)
	case *r.Version != ProtocolVersion:
		return fmt.Errorf("%w: incompatible version %d, want %d", ErrProtocol, *r.Version, ProtocolVersion)
	case r.OK == nil:
		return fmt.Errorf("%w: missing ok", ErrProtocol)
	}

	if *r.OK {
		if r.Result == nil {
			return fmt.Errorf("%w: successful response without result", ErrProtocol)
		}
		if r.Error != nil {
			return fmt.Errorf("%w: successful response with error", ErrProtocol)
		}
		return nil
	}

	if r.Error == nil {
		return fmt.Errorf("%w: failed response without error", ErrProtocol)
	}
	if r.Result != nil {
		return fmt.Errorf("%w: failed response with result", ErrProtocol)
	}
	if r.Error.Code == nil || *r.Error.Code == "" {
		return fmt.Errorf("%w: error without code", ErrProtocol)
	}
	if r.Error.Message == nil {
		return fmt.Errorf("%w: error without message", ErrProtocol)
	}
	return nil
}

// TaskError is a valid error response: the runtime processed the request and
// reported a failure. Unlike cancellation, it is a processing outcome.
type TaskError struct {
	Code    string
	Message string
}

func (e *TaskError) Error() string {
	return fmt.Sprintf("python task failed: %s: %s", e.Code, e.Message)
}

// Unwrap lets callers match unsupported operations with ErrUnsupportedTask,
// as for task types the Go executor rejects.
func (e *TaskError) Unwrap() error {
	if e.Code == "unsupported_operation" {
		return ErrUnsupportedTask
	}
	return nil
}
