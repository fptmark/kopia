package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/snapshot"
)

func queueTestServer(t *testing.T) (*Server, *snapVerifyRegistry) {
	t.Helper()

	s, _, _ := newHistoryServer(t)
	cr := &connectedRepo{}
	s.repos["nas"] = cr

	return s, &cr.snapVerifs
}

func TestWaitingVerifiesAreListedBehindTheOneRunning(t *testing.T) {
	s, reg := queueTestServer(t)

	ahead := &runningVerify{SnapshotID: "s1", Source: "u@h:/Users/me/Downloads", Mode: taskstore.VerifyModeFull, Percent: 100, State: "running", StartedAt: time.Now().Add(-time.Minute)}
	waiting := &runningVerify{
		SnapshotID: "s2", Source: "u@h:/Users/me", Mode: taskstore.VerifyModeSample, Percent: 35, State: "queued",
		StartedAt: time.Now(), SnapshotTime: time.Now().Add(-time.Hour),
	}
	require.True(t, reg.add(ahead))
	require.True(t, reg.add(waiting))

	got := s.queuedVerifies()
	require.Len(t, got, 1, "the running one is a task, not a waiting entry")
	require.Equal(t, "nas", got[0].RepoID)
	require.Equal(t, "s2", got[0].SnapshotID)
	require.Equal(t, "/Users/me", got[0].Path)
	require.Equal(t, "/Users/me/Downloads", got[0].WaitingFor)
	require.InDelta(t, 35, got[0].Percent, 0)
}

func TestCancellingAWaitingVerifyTakesItOutOfTheLine(t *testing.T) {
	s, reg := queueTestServer(t)

	// the line is taken: one verify holds the turn
	reg.turn() <- struct{}{}

	rv := &runningVerify{SnapshotID: "s2", Source: "u@h:/Users/me", Mode: taskstore.VerifyModeFull, Percent: 100, State: "queued", StartedAt: time.Now()}
	require.True(t, reg.add(rv))

	done := make(chan error, 1)

	go func() { done <- s.runQueuedVerify(context.Background(), "nas", nil, &snapshot.Manifest{}, rv) }()

	require.Never(t, func() bool { return len(done) > 0 }, 100*time.Millisecond, 10*time.Millisecond, "it waits for its turn")

	cancel := func(body any) *apiError {
		raw, err := json.Marshal(body)
		require.NoError(t, err)

		rc := requestContext{srv: s, body: raw, req: httptest.NewRequest(http.MethodPost, "/api/v1/verifies/queued/cancel", nil)}
		_, apiErr := handleCancelQueuedVerify(context.Background(), rc)

		return apiErr
	}

	require.Nil(t, cancel(map[string]any{"repoId": "nas", "snapshotId": "s2", "mode": "full"}))

	select {
	case err := <-done:
		require.ErrorContains(t, err, "canceled while waiting")
	case <-time.After(5 * time.Second):
		t.Fatal("a canceled verify kept waiting")
	}

	reg.remove(rv)
	require.Empty(t, s.queuedVerifies())

	require.NotNil(t, cancel(map[string]any{"repoId": "nas", "snapshotId": "s2", "mode": "full"}), "nothing is waiting any more")
	require.NotNil(t, cancel(map[string]any{"repoId": "nas", "snapshotId": "s2", "mode": "bogus"}))

	// the one that holds the turn is not touched, and the turn is still taken
	require.Len(t, reg.turn(), 1)
}

func TestARunningVerifyCannotBeCanceledAsAWaitingOne(t *testing.T) {
	_, reg := queueTestServer(t)

	rv := &runningVerify{SnapshotID: "s1", Source: "u@h:/x", Mode: taskstore.VerifyModeFull, Percent: 100, State: "running"}
	require.True(t, reg.add(rv))
	require.False(t, reg.cancelQueued("s1", taskstore.VerifyModeFull, 100))
}
