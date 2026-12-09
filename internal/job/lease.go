package job

import "time"

func validateLease(
	j Job,
	workerID string,
	token string,
	now time.Time,
) error {
	if j.WorkerID != workerID {
		return ErrWorkerMismatch
	}

	if token == "" || j.LeaseToken != token {
		return ErrLeaseMismatch
	}

	if !now.Before(j.LeaseExpiresAt) {
		return ErrLeaseExpired
	}

	return nil
}
