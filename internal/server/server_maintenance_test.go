package server

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/notification/notifytemplate"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/maintenance"
)

type testServer struct {
	mu sync.Mutex

	runCounter            atomic.Int32
	refreshSchedulerCount atomic.Int32

	log func(msg string, args ...any)

	// +checklocks:mu
	err error
	// +checklocks:mu
	deferReason string
	// +checklocks:mu
	wokeFromSleep bool
}

func (s *testServer) deferralReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.deferReason
}

func (s *testServer) stableDeferralReason() string { return s.deferralReason() }

func (s *testServer) justWokeFromSleep() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.wokeFromSleep
}

func (s *testServer) runMaintenanceTask(ctx context.Context, _ string, dr repo.DirectRepository) error {
	s.runCounter.Add(1)

	if s.log != nil {
		s.log("runMaintenanceTask")
	}

	s.mu.Lock()
	ne := s.err
	s.err = nil
	s.mu.Unlock()

	return ne
}

func (s *testServer) refreshScheduler(reason string) {
	s.refreshSchedulerCount.Add(1)
}

func (s *testServer) enableErrorNotifications() bool {
	return false
}

func (s *testServer) notificationTemplateOptions() notifytemplate.Options {
	return notifytemplate.DefaultOptions
}

func TestServerMaintenance(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	require.NoError(t, repo.DirectWriteSession(ctx, env.RepositoryWriter, repo.WriteSessionOptions{}, func(ctx context.Context, dw repo.DirectRepositoryWriter) error {
		return maintenance.SetParams(ctx, dw, &maintenance.Params{
			Owner: env.Repository.ClientOptions().UsernameAtHost(),
			QuickCycle: maintenance.CycleParams{
				Enabled:  true,
				Interval: 5 * time.Second,
			},
			FullCycle: maintenance.CycleParams{
				Enabled:  true,
				Interval: 10 * time.Second,
			},
		})
	}))

	ts := &testServer{log: t.Logf}

	mm := maybeStartMaintenanceManager(ctx, "r1", env.RepositoryWriter, ts, time.Minute)
	require.Equal(t, time.Time{}, mm.nextMaintenanceNoEarlierThan)

	defer mm.stop(ctx)

	// trigger and make sure it runs
	mm.trigger()
	require.Eventually(t, func() bool {
		return ts.runCounter.Load() == 1 && ts.refreshSchedulerCount.Load() == 1
	}, 3*time.Second, 10*time.Millisecond)

	ts.mu.Lock()
	ts.err = errors.New("some error")
	ts.mu.Unlock()

	mm.trigger()

	require.Eventually(t, func() bool {
		mm.mu.Lock()
		defer mm.mu.Unlock()

		return ts.runCounter.Load() == 2 && !mm.nextMaintenanceNoEarlierThan.IsZero()
	}, 3*time.Second, 10*time.Millisecond)

	// after a failure next maintenance time should be deferred by a minute.
	require.Greater(t, mm.nextMaintenanceTime().Sub(clock.Now()), 50*time.Second)
}

// TestMaintenanceTriggerDefersInsteadOfRunning closes the same gap scheduleAutomaticSnapshot/
// scheduleAutomaticVerify already close for Snapshot/Verify: the scheduler can fire a due time it computed
// earlier, before the lid closed, with no recheck of its own. A deferred trigger must not run maintenance,
// and must push the cached next-attempt time out instead of leaving it zeroed (which would otherwise make
// the scheduler stop offering this item forever, since only a real run's own refresh() sets it again).
func TestMaintenanceTriggerDefersInsteadOfRunning(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	require.NoError(t, repo.DirectWriteSession(ctx, env.RepositoryWriter, repo.WriteSessionOptions{}, func(ctx context.Context, dw repo.DirectRepositoryWriter) error {
		return maintenance.SetParams(ctx, dw, &maintenance.Params{
			Owner: env.Repository.ClientOptions().UsernameAtHost(),
			QuickCycle: maintenance.CycleParams{
				Enabled:  true,
				Interval: 5 * time.Second,
			},
		})
	}))

	ts := &testServer{log: t.Logf, deferReason: "Lid closed on battery -- deferred until the lid opens or it's plugged in."}

	mm := maybeStartMaintenanceManager(ctx, "r1", env.RepositoryWriter, ts, time.Minute)
	defer mm.stop(ctx)

	before := mm.nextMaintenanceTime()
	require.False(t, before.IsZero(), "a normal schedule starts with a real next-attempt time")

	mm.trigger()

	// give a wrongly-still-running goroutine a chance to prove the deferral failed
	time.Sleep(50 * time.Millisecond)
	require.Equal(t, int32(0), ts.runCounter.Load(), "a deferred trigger must not run maintenance")

	after := mm.nextMaintenanceTime()
	require.False(t, after.IsZero(), "deferring must not leave the schedule silently stuck at zero forever")
	require.GreaterOrEqual(t, after.Sub(clock.Now()), deferRecheckInterval-time.Second)

	// once nothing defers it any longer, the very next trigger runs normally
	ts.mu.Lock()
	ts.deferReason = ""
	ts.mu.Unlock()

	mm.trigger()
	require.Eventually(t, func() bool {
		return ts.runCounter.Load() == 1
	}, 3*time.Second, 10*time.Millisecond)
}

func TestServerMaintenanceReadOnlyRepoConnection(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	require.NoError(t, repo.DirectWriteSession(ctx, env.RepositoryWriter, repo.WriteSessionOptions{}, func(ctx context.Context, dw repo.DirectRepositoryWriter) error {
		return maintenance.SetParams(ctx, dw, &maintenance.Params{
			Owner: env.Repository.ClientOptions().UsernameAtHost(),
			QuickCycle: maintenance.CycleParams{
				Enabled:  true,
				Interval: 5 * time.Second,
			},
			FullCycle: maintenance.CycleParams{
				Enabled:  true,
				Interval: 10 * time.Second,
			},
		})
	}))

	dr, ok := env.Repository.(repo.DirectRepository)
	require.True(t, ok, "not a direct repository connection")

	dr.Refresh(ctx)

	// make repo read-only
	co := env.Repository.ClientOptions()
	co.ReadOnly = true

	repo.SetClientOptions(ctx, env.ConfigFile(), co)

	env.MustReopen(t)

	ts := &testServer{log: t.Logf}
	mm := maybeStartMaintenanceManager(ctx, "r1", env.RepositoryWriter, ts, time.Minute)

	require.Nil(t, mm, "maintenance task should not be created on read-only repo")
}
