package main

import "testing"

// realWorkerID es el ID que registra el worker real (cmd/stream-client).
const realWorkerID = "desktop-01"

func TestRegistrationRequestDoesNotImpersonateRealWorker(t *testing.T) {
	req := registrationRequest()

	if req.GetWorkerId() == "" {
		t.Fatal("worker_id is empty; the coordinator rejects it")
	}
	if req.GetWorkerId() == realWorkerID {
		t.Fatalf("worker_id = %q, collides with the real worker", req.GetWorkerId())
	}
}

func TestRegistrationRequestAnnouncesNoCapabilities(t *testing.T) {
	// El cliente solo registra y envía heartbeats: no ejecuta ningún tipo de
	// job, así que no debe anunciar ninguno.
	if caps := registrationRequest().GetCapabilities(); len(caps) != 0 {
		t.Fatalf("capabilities = %v, want none", caps)
	}
}
