package messaging

type JobMessage struct {
	Version uint32 `json:"version"`
	JobID   string `json:"job_id"`
}
