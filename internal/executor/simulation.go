package executor

import (
	"context"
	"fmt"
	"time"
)

func simulate(
	ctx context.Context,
	task Task,
	progress ProgressFunc,
	interval time.Duration,
) (string, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for step := 1; step <= 10; step++ {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
			percent := uint32(step * 10)
			if err := progress(percent); err != nil {
				return "", err
			}
		}
	}
	return fmt.Sprintf("successfully processed: %s", task.Input), nil
}
