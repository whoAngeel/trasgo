package grpcapi

import (
	"context"
	"errors"
	"log"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/grpctls"
	"github.com/whoAngeel/worker/internal/workercontrol"
)

const workerControlLookupTimeout = 2 * time.Second

// HandleHeartbeat updates the in-memory registry with the worker state and
// the availability reported by the worker, and returns a heartbeat response
// carrying the persisted desired availability. It is shared by the Connect
// stream and the unary Heartbeat RPC.
func (s *Server) HandleHeartbeat(
	ctx context.Context,
	workerID string,
	heartbeat *pb.HeartbeatRequest,
) (*pb.HeartbeatResponse, error) {
	state, err := parseWorkerState(heartbeat.GetState())
	if err != nil {
		return nil, err
	}

	now := s.now()
	appliedMode := appliedModeFromProto(heartbeat.GetAppliedMode())
	appliedRevision := heartbeat.GetAppliedRevision()

	changed, exists := s.workers.RecordHeartbeat(
		workerID,
		state,
		appliedMode,
		appliedRevision,
		now,
	)
	if !exists {
		return nil, status.Error(
			codes.NotFound,
			"worker not registered",
		)
	}
	if changed {
		log.Printf(
			"worker availability applied worker=%s mode=%s revision=%d",
			workerID,
			appliedMode,
			appliedRevision,
		)
	}

	resp := &pb.HeartbeatResponse{
		ServerTime: now.Unix(),
	}
	s.fillDesiredAvailability(ctx, workerID, resp)
	return resp, nil
}

func (s *Server) fillDesiredAvailability(
	ctx context.Context,
	fallbackWorkerID string,
	resp *pb.HeartbeatResponse,
) {
	if s.config.WorkerControl == nil {
		resp.DesiredStatus = pb.DesiredStatus_DESIRED_STATUS_UNAVAILABLE
		return
	}

	workerID := fallbackWorkerID
	if peerID, err := grpctls.PeerWorkerID(ctx); err == nil && peerID != "" {
		workerID = peerID
	}

	lookupCtx, cancel := context.WithTimeout(ctx, workerControlLookupTimeout)
	defer cancel()

	desired, err := s.config.WorkerControl.Get(lookupCtx, workerID)
	if errors.Is(err, workercontrol.ErrNotFound) {
		resp.DesiredStatus = pb.DesiredStatus_DESIRED_STATUS_NOT_SET
		return
	}
	if err != nil {
		log.Printf(
			"worker control lookup failed worker=%s: %v",
			workerID,
			err,
		)
		resp.DesiredStatus = pb.DesiredStatus_DESIRED_STATUS_UNAVAILABLE
		return
	}

	mode, ok := desiredModeToProto(desired.Mode)
	if !ok {
		log.Printf(
			"worker control returned invalid mode worker=%s mode=%q",
			workerID,
			desired.Mode,
		)
		resp.DesiredStatus = pb.DesiredStatus_DESIRED_STATUS_UNAVAILABLE
		return
	}

	resp.DesiredStatus = pb.DesiredStatus_DESIRED_STATUS_SET
	resp.DesiredMode = mode
	resp.DesiredRevision = desired.Revision
}

func desiredModeToProto(mode workercontrol.Mode) (pb.DesiredMode, bool) {
	switch mode {
	case workercontrol.ModeEnabled:
		return pb.DesiredMode_DESIRED_MODE_ENABLED, true
	case workercontrol.ModePaused:
		return pb.DesiredMode_DESIRED_MODE_PAUSED, true
	default:
		return pb.DesiredMode_DESIRED_MODE_UNSPECIFIED, false
	}
}

func appliedModeFromProto(mode pb.DesiredMode) string {
	switch mode {
	case pb.DesiredMode_DESIRED_MODE_ENABLED:
		return string(workercontrol.ModeEnabled)
	case pb.DesiredMode_DESIRED_MODE_PAUSED:
		return string(workercontrol.ModePaused)
	default:
		return ""
	}
}
