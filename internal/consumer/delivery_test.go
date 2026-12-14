package consumer

import (
	"testing"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

func TestDecodeJobMessageRejectsUnsupportedVersion(t *testing.T) {
	for _, data := range []string{
		`{"version":2,"job_id":"job-1"}`,
		`{"version":0,"job_id":"job-1"}`,
	} {
		msg := &fakeMsg{data: []byte(data)}

		if _, ok := decodeJobMessage(msg); ok {
			t.Errorf(
				"decodeJobMessage(%s) = ok, want rejected",
				data,
			)
		}
	}

	msg := &fakeMsg{data: []byte(`{"version":1,"job_id":"job-1"}`)}

	got, ok := decodeJobMessage(msg)
	if !ok {
		t.Fatal("decodeJobMessage(version=1) = rejected, want accepted")
	}
	if got != "job-1" {
		t.Errorf("jobID = %q, want %q", got, "job-1")
	}
}

func validGrantedResponse(jobID string) *pb.AcquireJobResponse {
	return &pb.AcquireJobResponse{
		Decision: pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED,
		Assignment: &pb.JobAssignment{
			JobId:   jobID,
			JobType: "simulation",
			Input:   "input",
		},
		Lease: &pb.JobLease{
			Ref: &pb.LeaseRef{
				WorkerId: "desktop-01",
				Attempt:  1,
				Token:    "lease-token",
			},
			ExpiresAtUnixMs: 1_000,
			TtlSeconds:      30,
			RemainingMs:     29_000,
		},
	}
}

func TestValidateGranted(t *testing.T) {
	const (
		jobID    = "job-1"
		workerID = "desktop-01"
	)

	tests := []struct {
		name    string
		mutate  func(*pb.AcquireJobResponse)
		wantErr bool
	}{
		{
			name:   "válida",
			mutate: func(*pb.AcquireJobResponse) {},
		},
		{
			name:    "sin assignment",
			mutate:  func(r *pb.AcquireJobResponse) { r.Assignment = nil },
			wantErr: true,
		},
		{
			name: "job_id distinto",
			mutate: func(r *pb.AcquireJobResponse) {
				r.Assignment.JobId = "otro"
			},
			wantErr: true,
		},
		{
			name: "sin job_type",
			mutate: func(r *pb.AcquireJobResponse) {
				r.Assignment.JobType = ""
			},
			wantErr: true,
		},
		{
			name:    "sin lease",
			mutate:  func(r *pb.AcquireJobResponse) { r.Lease = nil },
			wantErr: true,
		},
		{
			name: "sin lease ref",
			mutate: func(r *pb.AcquireJobResponse) {
				r.Lease.Ref = nil
			},
			wantErr: true,
		},
		{
			name: "worker distinto",
			mutate: func(r *pb.AcquireJobResponse) {
				r.Lease.Ref.WorkerId = "otro"
			},
			wantErr: true,
		},
		{
			name: "sin token",
			mutate: func(r *pb.AcquireJobResponse) {
				r.Lease.Ref.Token = ""
			},
			wantErr: true,
		},
		{
			name: "attempt cero",
			mutate: func(r *pb.AcquireJobResponse) {
				r.Lease.Ref.Attempt = 0
			},
			wantErr: true,
		},
		{
			name: "sin vencimiento",
			mutate: func(r *pb.AcquireJobResponse) {
				r.Lease.ExpiresAtUnixMs = 0
			},
			wantErr: true,
		},
		{
			name: "sin presupuesto restante",
			mutate: func(r *pb.AcquireJobResponse) {
				r.Lease.RemainingMs = 0
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := validGrantedResponse(jobID)
			tt.mutate(resp)

			err := validateGranted(resp, jobID, workerID)
			if tt.wantErr && err == nil {
				t.Fatal("validateGranted() error = nil, want error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("validateGranted() error = %v, want nil", err)
			}
		})
	}

	if err := validateGranted(nil, jobID, workerID); err == nil {
		t.Fatal("validateGranted(nil) error = nil, want error")
	}
}
