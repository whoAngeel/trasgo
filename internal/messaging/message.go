package messaging

// JobMessageVersion es la única versión de mensaje que el consumer acepta.
const JobMessageVersion uint32 = 1

type JobMessage struct {
	Version uint32 `json:"version"`
	JobID   string `json:"job_id"`
}
