package worker

import "time"

type State string

const (
	StateUnspecified State = "unspecified"
	StateOffline     State = "offline"
	StateIdle        State = "idle"
	StateBusy        State = "busy"
	StatePaused      State = "paused"
)

type Worker struct {
	ID           string
	Hostname     string
	GPUModel     string
	VRAMBytes    uint64
	Capabilities []string
	State        State
	RegisteredAt time.Time
	LastSeen     time.Time
}

func (w Worker) EffectiveState(
	now time.Time,
	ttl time.Duration,
) State {
	if now.Sub(w.LastSeen) >= ttl {
		return StateOffline
	}
	return w.State
}
