package job

import (
	"fmt"
	"strings"
)

// ValidateNew comprueba que j represente un trabajo recién creado.
//
// Create solo debe persistir trabajos nuevos, no restaurar trabajos
// existentes. Por eso rechazamos cualquier campo que describa ejecución,
// lease o finalización, en lugar de descartarlo silenciosamente.
func ValidateNew(j Job) error {
	switch j.Type {
	case TypeSimulation, TypeOCR, TypeDetection, TypeMatmul:
	default:
		return fmt.Errorf("%w: invalid type", ErrInvalidJob)
	}

	if j.Type == TypeOCR {
		if j.DocumentID == "" {
			return fmt.Errorf("%w: ocr requires a document", ErrInvalidJob)
		}
	} else if j.DocumentID != "" {
		return fmt.Errorf(
			"%w: document is only valid for ocr jobs",
			ErrInvalidJob,
		)
	}

	if j.ID == "" {
		return fmt.Errorf("%w: missing id", ErrInvalidJob)
	}

	if strings.TrimSpace(j.Input) == "" {
		return fmt.Errorf("%w: input is required", ErrInvalidJob)
	}

	if j.State != StatePending {
		return fmt.Errorf("%w: state must be pending", ErrInvalidJob)
	}

	if j.Progress != 0 {
		return fmt.Errorf("%w: progress must be zero", ErrInvalidJob)
	}

	if j.Attempt != 0 {
		return fmt.Errorf("%w: attempt must be zero", ErrInvalidJob)
	}

	if j.WorkerID != "" {
		return fmt.Errorf("%w: worker must be empty", ErrInvalidJob)
	}

	if j.LeaseToken != "" ||
		j.AcquireRequestID != "" ||
		!j.LeaseExpiresAt.IsZero() {
		return fmt.Errorf("%w: lease fields must be empty", ErrInvalidJob)
	}

	if j.Result != "" || j.Error != "" {
		return fmt.Errorf("%w: result and error must be empty", ErrInvalidJob)
	}

	if j.Completion != (CompletionReceipt{}) {
		return fmt.Errorf("%w: completion receipt must be empty", ErrInvalidJob)
	}

	if !j.StartedAt.IsZero() || !j.FinishedAt.IsZero() {
		return fmt.Errorf("%w: started/finished must be empty", ErrInvalidJob)
	}

	if j.CreatedAt.IsZero() || j.UpdatedAt.IsZero() {
		return fmt.Errorf(
			"%w: created/updated timestamps are required",
			ErrInvalidJob,
		)
	}

	return nil
}
