package server

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
)

// queuedVerify is a verification that has been accepted but is waiting for the one ahead of it: verifications run
// one at a time per target, and a waiting one has no task yet, so the Tasks list would not otherwise show it.
type queuedVerify struct {
	RepoID       string    `json:"repoId"`
	SnapshotID   string    `json:"snapshotId"`
	Mode         string    `json:"mode"`
	Percent      float64   `json:"percent"`
	UserName     string    `json:"userName"`
	Host         string    `json:"host"`
	Path         string    `json:"path"`
	SnapshotTime time.Time `json:"snapshotTime"`
	QueuedAt     time.Time `json:"queuedAt"`
	// WaitingFor is the folder of the verification running ahead of it, when there is one.
	WaitingFor string `json:"waitingFor,omitempty"`
}

type queuedVerifiesResponse struct {
	Queued []queuedVerify `json:"queued"`
}

// queuedVerifies lists every target's waiting verifications, longest waiting first.
func (s *Server) queuedVerifies() []queuedVerify {
	s.serverMutex.RLock()

	ids := make([]string, 0, len(s.repos))
	for id := range s.repos {
		ids = append(ids, id)
	}

	s.serverMutex.RUnlock()

	out := []queuedVerify{}

	for _, id := range ids {
		all := s.snapVerifsFor(id).list(nil)

		ahead := ""

		for _, r := range all {
			if r.State == "running" {
				ahead = parseSource(r.Source).Path
			}
		}

		for _, r := range all {
			if r.State != "queued" || r.canceled {
				continue
			}

			src := parseSource(r.Source)
			out = append(out, queuedVerify{
				RepoID: id, SnapshotID: r.SnapshotID, Mode: r.Mode, Percent: r.Percent,
				UserName: src.UserName, Host: src.Host, Path: src.Path,
				SnapshotTime: r.SnapshotTime, QueuedAt: r.StartedAt, WaitingFor: ahead,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].QueuedAt.Before(out[j].QueuedAt) })

	return out
}

// handleQueuedVerifies lists the verifications waiting for their turn, on every target.
func handleQueuedVerifies(_ context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, requestError(serverapi.ErrorNotConnected, "verification is not available")
	}

	return queuedVerifiesResponse{Queued: srv.queuedVerifies()}, nil
}

type cancelQueuedVerifyRequest struct {
	RepoID     string  `json:"repoId"`
	SnapshotID string  `json:"snapshotId"`
	Mode       string  `json:"mode"`
	Percent    float64 `json:"percent"`
}

// handleCancelQueuedVerify takes a waiting verification out of the line.
func handleCancelQueuedVerify(_ context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, requestError(serverapi.ErrorNotConnected, "verification is not available")
	}

	var req cancelQueuedVerifyRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	switch req.Mode {
	case taskstore.VerifyModeFull, taskstore.VerifyModeNew:
		req.Percent = 100
	case taskstore.VerifyModeSample:
	default:
		return nil, requestError(serverapi.ErrorMalformedRequest, "mode is full, sample or new")
	}

	if !srv.snapVerifsFor(req.RepoID).cancelQueued(req.SnapshotID, req.Mode, req.Percent) {
		return nil, requestError(serverapi.ErrorNotFound, "that verification is not waiting any more")
	}

	return &serverapi.Empty{}, nil
}
