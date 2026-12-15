package consumer

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestConfigWithDefaults(t *testing.T) {
	got := Config{WorkerID: "desktop-01"}.withDefaults()

	if got.CoordinatorAddr != defaultCoordinatorAddr {
		t.Errorf(
			"CoordinatorAddr = %q, want %q",
			got.CoordinatorAddr,
			defaultCoordinatorAddr,
		)
	}
	if got.FetchWait != defaultFetchWait {
		t.Errorf("FetchWait = %s, want %s", got.FetchWait, defaultFetchWait)
	}
	if got.RPCTimeout != defaultRPCTimeout {
		t.Errorf("RPCTimeout = %s, want %s", got.RPCTimeout, defaultRPCTimeout)
	}
	if got.RetryDelay != defaultRetryDelay {
		t.Errorf("RetryDelay = %s, want %s", got.RetryDelay, defaultRetryDelay)
	}
	if got.LeaseRenewInterval != defaultLeaseRenewInterval {
		t.Errorf(
			"LeaseRenewInterval = %s, want %s",
			got.LeaseRenewInterval,
			defaultLeaseRenewInterval,
		)
	}
	if got.AckRenewInterval != defaultAckRenewInterval {
		t.Errorf(
			"AckRenewInterval = %s, want %s",
			got.AckRenewInterval,
			defaultAckRenewInterval,
		)
	}
	if got.MaxExecutionTime != defaultMaxExecutionTime {
		t.Errorf(
			"MaxExecutionTime = %s, want %s",
			got.MaxExecutionTime,
			defaultMaxExecutionTime,
		)
	}
}

func TestConfigWithDefaultsKeepsExplicitValues(t *testing.T) {
	input := Config{
		WorkerID:           "desktop-01",
		CoordinatorAddr:    "coordinator:50051",
		FetchWait:          time.Second,
		RPCTimeout:         2 * time.Second,
		RetryDelay:         3 * time.Second,
		LeaseRenewInterval: 8 * time.Second,
		AckRenewInterval:   9 * time.Second,
		MaxExecutionTime:   10 * time.Minute,
	}

	got := input.withDefaults()

	if got != input {
		t.Errorf("withDefaults() = %+v, want %+v", got, input)
	}
}

func TestConfigValidate(t *testing.T) {
	valid := Config{
		WorkerID:           "desktop-01",
		RPCTimeout:         3 * time.Second,
		LeaseRenewInterval: 10 * time.Second,
		AckRenewInterval:   10 * time.Second,
		MaxExecutionTime:   5 * time.Minute,
	}

	tests := []struct {
		name    string
		config  Config
		wantErr bool
	}{
		{
			name:    "worker ID vacío",
			config:  Config{},
			wantErr: true,
		},
		{
			name:   "válida",
			config: valid,
		},
		{
			name: "lease renew cero",
			config: func() Config {
				c := valid
				c.LeaseRenewInterval = 0
				return c
			}(),
			wantErr: true,
		},
		{
			name: "ack renew cero",
			config: func() Config {
				c := valid
				c.AckRenewInterval = 0
				return c
			}(),
			wantErr: true,
		},
		{
			name: "max execution cero",
			config: func() Config {
				c := valid
				c.MaxExecutionTime = 0
				return c
			}(),
			wantErr: true,
		},
		{
			name: "lease renew sin margen",
			config: func() Config {
				c := valid
				c.LeaseRenewInterval = 28 * time.Second
				return c
			}(),
			wantErr: true,
		},
		{
			name: "ack renew sin margen",
			config: func() Config {
				c := valid
				c.AckRenewInterval = 28 * time.Second
				return c
			}(),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr && err == nil {
				t.Fatal("Validate() error = nil, want error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("Validate() error = %v, want nil", err)
			}
		})
	}
}

func TestNewRejectsMissingWorkerID(t *testing.T) {
	if _, err := New(nil, nil, nil, Config{}); err == nil {
		t.Fatal("New() error = nil, want error for empty worker ID")
	}
}

func TestNewRejectsMissingBroker(t *testing.T) {
	_, err := New(
		nil,
		nil,
		nil,
		Config{WorkerID: "desktop-01"},
	)
	if err == nil {
		t.Fatal("New() error = nil, want error for nil broker")
	}
}

func TestBusyReportsState(t *testing.T) {
	c := &Consumer{busy: new(atomic.Bool)}

	if c.Busy() {
		t.Fatal("Busy() = true, want false")
	}

	c.busy.Store(true)
	if !c.Busy() {
		t.Fatal("Busy() = false, want true")
	}
}

func TestOpenWithClientRejectsNilCoordinator(t *testing.T) {
	_, err := OpenWithClient(
		context.Background(),
		Config{WorkerID: "desktop-01"},
		nil,
	)
	if err == nil {
		t.Fatal("OpenWithClient() error = nil, want error")
	}
}

func TestCloseOnNilConsumer(t *testing.T) {
	var c *Consumer

	if err := c.Close(); err != nil {
		t.Fatalf("Close() error = %v, want nil", err)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	c := &Consumer{}

	if err := c.Close(); err != nil {
		t.Fatalf("primer Close() error = %v, want nil", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("segundo Close() error = %v, want nil", err)
	}
}

func TestOpenNATSRequiresConfiguration(t *testing.T) {
	_, _, err := openNATS(context.Background(), Config{WorkerID: "desktop-01"})
	if err == nil || !strings.Contains(err.Error(), "NATS configuration is required") {
		t.Fatalf("openNATS() error = %v, want missing configuration error", err)
	}
}
