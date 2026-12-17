package monitor

import (
	"time"

	"github.com/whoAngeel/worker/internal/job"
)

// WorkerCounts is the operational worker summary included in the overview
// snapshot. Offline and stale are not mutually exclusive: stale counts the
// workers whose heartbeat data is no longer current.
type WorkerCounts struct {
	Idle    int `json:"idle"`
	Busy    int `json:"busy"`
	Paused  int `json:"paused"`
	Offline int `json:"offline"`
	Stale   int `json:"stale"`
}

// JobCounts is the per-state job summary included in the overview snapshot.
type JobCounts struct {
	Pending   int `json:"pending"`
	Assigned  int `json:"assigned"`
	Running   int `json:"running"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
	Canceled  int `json:"canceled"`
}

// OverviewSnapshot is the composite read-only operational snapshot.
type OverviewSnapshot struct {
	CheckedAt    time.Time          `json:"checked_at"`
	Cursor       string             `json:"cursor"`
	Coordinator  CoordinatorHealth  `json:"coordinator"`
	Dependencies DependenciesHealth `json:"dependencies"`
	Workers      WorkerCounts       `json:"workers"`
	Jobs         JobCounts          `json:"jobs"`
}

// SummarizeWorkers counts effective worker states and stale/unavailable data.
func SummarizeWorkers(workers []MonitorWorker) WorkerCounts {
	var counts WorkerCounts
	for _, w := range workers {
		switch w.State {
		case "idle":
			counts.Idle++
		case "busy":
			counts.Busy++
		case "paused":
			counts.Paused++
		case "offline":
			counts.Offline++
		default:
			// Unavailable workers have no current in-memory state; with no
			// separate bucket in the overview contract they are counted as
			// offline data.
			counts.Offline++
		}
		if w.Stale || w.Unavailable {
			counts.Stale++
		}
	}
	return counts
}

// SummarizeJobs counts jobs by each state known to the domain.
func SummarizeJobs(jobs []job.Job) JobCounts {
	var counts JobCounts
	for _, j := range jobs {
		switch j.State {
		case job.StatePending:
			counts.Pending++
		case job.StateAssigned:
			counts.Assigned++
		case job.StateRunning:
			counts.Running++
		case job.StateCompleted:
			counts.Completed++
		case job.StateFailed:
			counts.Failed++
		case job.StateCanceled:
			counts.Canceled++
		}
	}
	return counts
}
