package server

import (
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/testlogging"
	"github.com/kopia/kopia/snapshot"
)

// testRetryTierSettings is a fixed, fast retry-tier configuration (1h threshold, 3 quick retries 1 minute
// apart, 5 occasional retries 5 minutes apart) shared by every test that needs classify's real math
// without caring about the exact values.
func testRetryTierSettings() retryTierSettings {
	return retryTierSettingsFromPreferences(serverapi.UIPreferences{
		RetryTierThresholdHours: 1,
		OftenRetryCount:         3, OftenRetryIntervalMinutes: 1,
		OccasionalRetryCount: 5, OccasionalRetryIntervalMinutes: 5,
	})
}

// failTimes returns a scriptable attempt function that fails its first n calls, then succeeds.
func failTimes(n int) func(call int) error {
	return func(call int) error {
		if call <= n {
			return errors.New("simulated failure")
		}

		return nil
	}
}

// setClock pins clock.Now() to t and restores the real clock when the test ends. Requires the
// "testing" build tag (clock.Now is a plain func otherwise, not an overridable var).
func setClock(tb testing.TB, t time.Time) {
	tb.Helper()

	orig := clock.Now
	clock.Now = func() time.Time { return t }
	tb.Cleanup(func() { clock.Now = orig })
}

func advanceClock(tb testing.TB, t time.Time) {
	tb.Helper()

	clock.Now = func() time.Time { return t }
}

func saveTestSnapshot(t *testing.T, env *repotesting.Environment, si snapshot.SourceInfo, start time.Time) {
	t.Helper()

	man := &snapshot.Manifest{
		Source:    si,
		StartTime: fs.UTCTimestampFromTime(start),
		EndTime:   fs.UTCTimestampFromTime(start),
	}

	_, err := snapshot.SaveSnapshot(testlogging.Context(t), env.RepositoryWriter, man)
	require.NoError(t, err)
}

// TestRefreshIntervalFloorsNonPositiveToDefault is the regression test for a real hang found integrating
// this port with a live server: most tests construct *Server via New(&Options{...}) without ever setting
// RefreshInterval, leaving it at Go's zero value (0). nextRefreshTime = clock.Now().Add(0) is already due
// immediately, forever -- "refresh" (and, since this port, the strictly more expensive tasks-future pass
// it runs alongside) fired in a tight loop with no delay between iterations, spawning goroutines faster
// than any one of them could finish and piling up without bound (reproduced live: a test with enough
// per-refresh work -- several real sources, real HTTP routing -- exhausted the process before finishing).
func TestRefreshIntervalFloorsNonPositiveToDefault(t *testing.T) {
	s := &Server{}

	s.options.RefreshInterval = 0
	require.Equal(t, defaultRefreshInterval, s.refreshInterval())

	s.options.RefreshInterval = -time.Hour
	require.Equal(t, defaultRefreshInterval, s.refreshInterval())

	s.options.RefreshInterval = 10 * time.Minute
	require.Equal(t, 10*time.Minute, s.refreshInterval(), "a real, positive interval must pass through unchanged")
}
