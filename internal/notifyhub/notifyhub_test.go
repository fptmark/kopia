package notifyhub_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/notifyhub"
)

type sent struct{ dest, title, body string }

type fakeProvider struct {
	mu       sync.Mutex
	got      []sent
	failures int // fail this many sends first
	calls    int
}

func (f *fakeProvider) Send(_ context.Context, d notifyhub.Destination, title, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls++

	if f.failures > 0 {
		f.failures--
		return errors.New("Messages is not running")
	}

	f.got = append(f.got, sent{d.ID, title, body})

	return nil
}

func (f *fakeProvider) titles() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []string
	for _, s := range f.got {
		out = append(out, s.dest+":"+s.title)
	}

	return out
}

func newHub(t *testing.T, ds []notifyhub.Destination, p *fakeProvider) (*notifyhub.Hub, *[]notifyhub.Entry) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "notification-destinations.json")
	require.NoError(t, notifyhub.Save(path, ds))

	var (
		mu  sync.Mutex
		log []notifyhub.Entry
	)

	h := &notifyhub.Hub{
		Path:      path,
		Providers: map[string]notifyhub.Provider{notifyhub.TypeIMessage: p, notifyhub.TypeMac: p},
		Record: func(e notifyhub.Entry) {
			mu.Lock()
			defer mu.Unlock()
			log = append(log, e)
		},
		Sleep: func(context.Context, time.Duration) {},
	}

	return h, &log
}

// dest builds a destination with the given failures and digest cadence; NotifyOnSuccess defaults to false
// and is set directly on the returned value when a test needs it on.
func dest(id string, failures []notifyhub.EventID, digestFreq string) notifyhub.Destination {
	d := notifyhub.NewDestination(id, notifyhub.TypeMac, id, "")
	d.Failures = failures
	d.Digest = notifyhub.Digest{Freq: digestFreq, Time: "08:00"}

	return d
}

func TestEmitSendsFailuresOnlyToDestinationsThatSelectedThem(t *testing.T) {
	p := &fakeProvider{}
	h, log := newHub(t, []notifyhub.Destination{
		dest("all", notifyhub.FailureEvents, notifyhub.FreqOff),
		dest("only-health", []notifyhub.EventID{notifyhub.EventHealth}, notifyhub.FreqOff),
		dest("none", nil, notifyhub.FreqOff),
	}, p)

	h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventFailed, Source: "/Users/me"})
	h.Wait()

	require.Equal(t, []sent{{"all", "Snapshot failed", "/Users/me could not be backed up."}}, p.got)
	require.Len(t, *log, 1)
	require.Equal(t, "sent", (*log)[0].Status)
	require.Equal(t, "failed", (*log)[0].Event)
}

// TestEventRepoIDReachesTheRecordedEntry is purely informational plumbing (the audit log's own display) --
// RepoID never reaches a message's title or body, and delivery/repeat-suppression stay shared across
// every connected repo (see multi-repo-implementation-plan.md's Stage 3c notes), which is exactly what this
// asserts: the id survives into the recorded Entry while the rendered message text does not change.
func TestEventRepoIDReachesTheRecordedEntry(t *testing.T) {
	p := &fakeProvider{}
	h, log := newHub(t, []notifyhub.Destination{
		dest("all", notifyhub.FailureEvents, notifyhub.FreqOff),
	}, p)

	h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventFailed, RepoID: "repo-a", Source: "/Users/me"})
	h.Wait()

	require.Equal(t, []sent{{"all", "Snapshot failed", "/Users/me could not be backed up."}}, p.got, "RepoID never reaches the message text")
	require.Len(t, *log, 1)
	require.Equal(t, "repo-a", (*log)[0].RepoID)
}

func TestSuccessIsImmediateOnlyWhenChosen(t *testing.T) {
	p := &fakeProvider{}
	now := dest("now", nil, notifyhub.FreqOff)
	now.NotifyOnSuccess = true

	h, _ := newHub(t, []notifyhub.Destination{
		now,
		dest("off", notifyhub.FailureEvents, notifyhub.FreqOff),
		dest("daily", notifyhub.FailureEvents, notifyhub.FreqDaily),
	}, p)

	h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventDone, Source: "/Users/me", Files: 662141, Elapsed: 16 * time.Second})
	h.Wait()

	require.Equal(t, []sent{{"now", "Snapshot completed", "/Users/me: 662,141 files, 0 skipped, 16s."}}, p.got)
}

// TestNotifyOnSuccessAndDigestAreIndependent is the point of splitting what used to be one Success.Freq
// value into two fields: a destination can have both an immediate ping on every success and a separate
// periodic digest, which a single mutually-exclusive enum could never express.
func TestNotifyOnSuccessAndDigestAreIndependent(t *testing.T) {
	both := dest("both", nil, notifyhub.FreqDaily)
	both.NotifyOnSuccess = true

	p := &fakeProvider{}
	h, _ := newHub(t, []notifyhub.Destination{both}, p)

	h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventDone, Source: "/Users/me", Files: 1, Elapsed: time.Second})
	h.Wait()
	require.Equal(t, []string{"both:Snapshot completed"}, p.titles(), "the immediate ping still fires")

	require.True(t, both.Digest.Scheduled(), "the digest is still scheduled, independent of the immediate ping")
}

func TestARepeatedFailureIsSentOnceThenRemindedAfterTheRepeatPeriod(t *testing.T) {
	now := time.Date(2026, 10, 22, 9, 0, 0, 0, time.Local)
	p := &fakeProvider{}
	h, _ := newHub(t, []notifyhub.Destination{dest("d", notifyhub.FailureEvents, notifyhub.FreqOff)}, p)
	h.Now = func() time.Time { return now }

	fail := func(src string) {
		h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventFailed, Source: src})
		h.Wait()
	}

	fail("/Users/me")

	for range 5 {
		now = now.Add(time.Hour)
		fail("/Users/me") // the hourly snapshot fails again
	}

	require.Len(t, p.got, 1, "the same failure is not repeated every hour")

	fail("/Applications")
	require.Len(t, p.got, 2, "another source is its own failure")

	now = now.Add(7 * time.Hour) // 12 hours after the first
	fail("/Users/me")
	require.Len(t, p.got, 3, "a failure that lasts is sent again after the default 12 hours")
}

// TestFailuresFromDifferentReposShareTheRepeatSuppressionWindow is Stage 3c's capstone: the user's explicit
// choice (multi-repo-implementation-plan.md) was to tag the audit log with a repo id purely for display,
// while keeping repeat-suppression and the digest shared across every connected repo -- not split per repo
// the way taskstore/verify were in earlier stages. This proves both halves of that choice in one test: the
// two repos' entries are tagged with their own distinct RepoID, and the second repo's identical failure is
// still suppressed by the first repo's repeat window (same mechanism as
// TestARepeatedFailureIsSentOnceThenRemindedAfterTheRepeatPeriod above, just across two repo ids instead of
// one repeat).
func TestFailuresFromDifferentReposShareTheRepeatSuppressionWindow(t *testing.T) {
	p := &fakeProvider{}
	h, log := newHub(t, []notifyhub.Destination{dest("d", notifyhub.FailureEvents, notifyhub.FreqOff)}, p)

	fail := func(repoID string) {
		h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventFailed, RepoID: repoID, Source: "/Users/me"})
		h.Wait()
	}

	fail("repo-a")
	fail("repo-b") // the identical source/kind, from a different repo, moments later

	require.Len(t, p.got, 1, "repo-b's failure is suppressed by repo-a's still-open repeat window, by design")
	require.Len(t, *log, 1)
	require.Equal(t, "repo-a", (*log)[0].RepoID, "only repo-a's own attempt was ever recorded")
}

func settingsHub(t *testing.T, repeat time.Duration, ds []notifyhub.Destination, p *fakeProvider) (*notifyhub.Hub, *time.Time) {
	t.Helper()

	h, _ := newHub(t, ds, p)
	require.NoError(t, notifyhub.SaveSettings(h.Path, notifyhub.Settings{RepeatSeconds: int(repeat / time.Second), Destinations: ds}))

	now := time.Date(2026, 10, 22, 9, 0, 0, 0, time.Local)
	h.Now = func() time.Time { return now }

	return h, &now
}

func TestTheRepeatPeriodIsTheUsersChoice(t *testing.T) {
	for _, tc := range []struct {
		period      time.Duration
		after       time.Duration
		wantMessage int
	}{
		{time.Hour, 61 * time.Minute, 2},
		{time.Hour, 59 * time.Minute, 1},
		{24 * time.Hour, 13 * time.Hour, 1},
		{24 * time.Hour, 25 * time.Hour, 2},
		{15 * time.Minute, 16 * time.Minute, 2},
		{15 * time.Minute, 14 * time.Minute, 1},
	} {
		p := &fakeProvider{}
		h, now := settingsHub(t, tc.period, []notifyhub.Destination{dest("d", notifyhub.FailureEvents, notifyhub.FreqOff)}, p)

		ev := notifyhub.Event{ID: notifyhub.EventMaint, Problem: notifyhub.ProblemMaintFailed}
		h.Emit(context.Background(), ev)
		h.Wait()

		*now = now.Add(tc.after)
		h.Emit(context.Background(), ev)
		h.Wait()

		require.Len(t, p.got, tc.wantMessage, "%v, after %v", tc.period, tc.after)
	}
}

func TestTheRepeatRuleAppliesToEveryFailureTypeIncludingTheWatchdog(t *testing.T) {
	p := &fakeProvider{}
	h, now := settingsHub(t, 12*time.Hour, []notifyhub.Destination{dest("d", notifyhub.FailureEvents, notifyhub.FreqOff)}, p)
	ctx := context.Background()

	events := []notifyhub.Event{
		{ID: notifyhub.EventHealth, Checks: []notifyhub.HealthCheck{notifyhub.CheckRecent, notifyhub.CheckSkips}},
		{ID: notifyhub.EventSkipped, Source: "/a", Skipped: 3, Files: 10},
		{ID: notifyhub.EventMaint, Problem: notifyhub.ProblemRepoUnreachable},
		{ID: notifyhub.EventWatchdog, Problem: notifyhub.ProblemServerDown},
	}

	for range 3 {
		for _, e := range events {
			h.Emit(ctx, e)
		}

		h.Wait() // the clock is only moved while nothing is being delivered
		*now = now.Add(10 * time.Minute)
	}

	require.Len(t, p.got, 4, "each failure once, however often it is reported")

	*now = now.Add(12 * time.Hour)

	for _, e := range events {
		h.Emit(ctx, e)
	}

	h.Wait()
	require.Len(t, p.got, 8, "and again after the period")
}

func TestAChangedProblemIsNewsAndIsSentAtOnce(t *testing.T) {
	p := &fakeProvider{}
	h, _ := settingsHub(t, 12*time.Hour, []notifyhub.Destination{dest("d", notifyhub.FailureEvents, notifyhub.FreqOff)}, p)
	ctx := context.Background()

	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventHealth, Checks: []notifyhub.HealthCheck{notifyhub.CheckRecent}})
	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventHealth, Checks: []notifyhub.HealthCheck{notifyhub.CheckRecent}})
	h.Wait()
	require.Len(t, p.got, 1)

	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventHealth, Checks: []notifyhub.HealthCheck{notifyhub.CheckSkips, notifyhub.CheckRecent}})
	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventHealth, Checks: []notifyhub.HealthCheck{notifyhub.CheckRecent, notifyhub.CheckSkips}}) // same set, other order
	h.Wait()
	require.Len(t, p.got, 2, "a different set of failing checks is sent, in any order once")
}

func TestTheRuleIsPerDestination(t *testing.T) {
	p := &fakeProvider{}
	a := dest("a", notifyhub.FailureEvents, notifyhub.FreqOff)
	b := dest("b", notifyhub.FailureEvents, notifyhub.FreqOff)
	h, _ := settingsHub(t, 12*time.Hour, []notifyhub.Destination{a}, p)
	ctx := context.Background()
	ev := notifyhub.Event{ID: notifyhub.EventWatchdog, Problem: notifyhub.ProblemServerDown}

	h.Emit(ctx, ev)
	h.Wait()
	require.Equal(t, []string{"a:Backup server is not running"}, p.titles())

	// a destination added while the problem goes on hears of it at its next report, not after 12 hours
	require.NoError(t, notifyhub.SaveSettings(h.Path, notifyhub.Settings{RepeatSeconds: 12 * 3600, Destinations: []notifyhub.Destination{a, b}}))
	h.Emit(ctx, ev)
	h.Wait()
	require.Equal(t, []string{"a:Backup server is not running", "b:Backup server is not running"}, p.titles())
}

func TestWhatWasSentSurvivesARestart(t *testing.T) {
	p := &fakeProvider{}
	h1, _ := settingsHub(t, 12*time.Hour, []notifyhub.Destination{dest("d", notifyhub.FailureEvents, notifyhub.FreqOff)}, p)
	store := &notifyhub.MemoryRepeat{}
	h1.Repeat = store

	ev := notifyhub.Event{ID: notifyhub.EventFailed, Source: "/Users/me"}
	h1.Emit(context.Background(), ev)
	h1.Wait()

	// a new process with the same store (the persistent one in the server) does not repeat the message
	h2 := &notifyhub.Hub{Path: h1.Path, Providers: h1.Providers, Repeat: store, Now: h1.Now}
	h2.Emit(context.Background(), ev)
	h2.Wait()
	require.Len(t, p.got, 1)

	// and still knows whom to tell when it ends
	h2.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventDone, Source: "/Users/me"})
	h2.Wait()
	require.Equal(t, []string{"d:Snapshot failed", "d:Snapshot works again"}, p.titles())
}

func TestACompletedSnapshotEndsTheFailureAndSaysSo(t *testing.T) {
	p := &fakeProvider{}
	h, _ := newHub(t, []notifyhub.Destination{dest("d", notifyhub.FailureEvents, notifyhub.FreqOff)}, p)
	ctx := context.Background()

	done := func(skipped int64) {
		h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventDone, Source: "/Users/me", Files: 10, Skipped: skipped})
		h.Wait()
	}

	done(0)
	require.Empty(t, p.got, "a success with nothing to end is silent")

	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventFailed, Source: "/Users/me"})
	h.Wait()
	done(0)
	require.Equal(t, []string{"d:Snapshot failed", "d:Snapshot works again"}, p.titles())

	done(0)
	require.Len(t, p.got, 2, "recovery is reported once")

	// skipped files: a snapshot that still skips files does not end the problem
	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventSkipped, Source: "/Users/me", Skipped: 6, Files: 10})
	h.Wait()
	done(6)
	require.Len(t, p.got, 3)
	done(0)
	require.Equal(t, "d:No more skipped files", p.titles()[3])

	// after recovery the next failure is reported at once, not held back
	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventFailed, Source: "/Users/me"})
	h.Wait()
	require.Len(t, p.got, 5)
}

func TestRecoveryGoesOnlyWhereFailuresGo(t *testing.T) {
	p := &fakeProvider{}
	h, _ := newHub(t, []notifyhub.Destination{
		dest("all", notifyhub.FailureEvents, notifyhub.FreqOff),
		dest("health", []notifyhub.EventID{notifyhub.EventHealth}, notifyhub.FreqOff),
	}, p)
	ctx := context.Background()

	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventFailed, Source: "/a"})
	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventDone, Source: "/a"})
	h.Wait()

	require.Equal(t, []string{"all:Snapshot failed", "all:Snapshot works again"}, p.titles())
}

func TestTheEndOfAProblemIsSentOnlyToThoseWhoHeardOfIt(t *testing.T) {
	p := &fakeProvider{}
	a := dest("heard", notifyhub.FailureEvents, notifyhub.FreqOff)
	b := dest("late", notifyhub.FailureEvents, notifyhub.FreqOff)
	h, _ := settingsHub(t, 12*time.Hour, []notifyhub.Destination{a}, p)
	ctx := context.Background()

	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventHealth, Checks: []notifyhub.HealthCheck{notifyhub.CheckRecent}})
	h.Wait()

	require.NoError(t, notifyhub.SaveSettings(h.Path, notifyhub.Settings{RepeatSeconds: 12 * 3600, Destinations: []notifyhub.Destination{a, b}}))
	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventHealth, Recovered: true})
	h.Wait()

	require.Equal(t, []string{"heard:Backup problem", "heard:Backup is healthy again"}, p.titles())

	h.Emit(ctx, notifyhub.Event{ID: notifyhub.EventHealth, Recovered: true})
	h.Wait()
	require.Len(t, p.got, 2, "the end is sent once")
}

func TestFailedSendIsRetriedThenLogged(t *testing.T) {
	var waits []time.Duration

	p := &fakeProvider{failures: 2}
	h, log := newHub(t, []notifyhub.Destination{dest("d", notifyhub.FailureEvents, notifyhub.FreqOff)}, p)
	h.Sleep = func(_ context.Context, d time.Duration) { waits = append(waits, d) }

	h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventMaint, Problem: notifyhub.ProblemMaintFailed})
	h.Wait()

	require.Equal(t, []time.Duration{10 * time.Second, time.Minute}, waits)
	require.Len(t, p.got, 1)
	require.Equal(t, 3, (*log)[0].Attempts)
	require.Equal(t, "sent", (*log)[0].Status)
}

func TestSendGivesUpAfterFourAttemptsAndRecordsTheError(t *testing.T) {
	p := &fakeProvider{failures: 100}
	h, log := newHub(t, []notifyhub.Destination{dest("d", notifyhub.FailureEvents, notifyhub.FreqOff)}, p)

	h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventMaint, Problem: notifyhub.ProblemMaintFailed})
	h.Wait()

	require.Equal(t, 4, p.calls)
	require.Equal(t, "failed", (*log)[0].Status)
	require.Contains(t, (*log)[0].Error, "Messages is not running")
}

func TestEmitWithoutOrWithBrokenFileDoesNothingAndDoesNotPanic(t *testing.T) {
	var logged []string

	h := &notifyhub.Hub{Path: filepath.Join(t.TempDir(), "none.json"), Logf: func(f string, a ...any) { logged = append(logged, f) }}
	h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventFailed})
	h.Wait()
	require.Empty(t, logged)

	bad := filepath.Join(t.TempDir(), "bad.json")
	require.NoError(t, os.WriteFile(bad, []byte("{broken"), 0o600))
	h = &notifyhub.Hub{Path: bad, Logf: func(f string, a ...any) { logged = append(logged, f) }}
	h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventFailed})
	h.Wait()
	require.Len(t, logged, 1)
}

func TestSendTestReportsFailuresAndLogsAsTest(t *testing.T) {
	p := &fakeProvider{failures: 1}
	h, log := newHub(t, []notifyhub.Destination{dest("a", nil, "off"), dest("b", nil, "off")}, p)

	err := h.SendTest(context.Background(), "")
	require.ErrorContains(t, err, "Messages is not running")
	require.Len(t, p.got, 1)
	require.Equal(t, "test", (*log)[0].Event)

	require.NoError(t, h.SendTest(context.Background(), "b"))
	require.ErrorContains(t, h.SendTest(context.Background(), "nope"), "no destination")
}

func TestSendSMTPTestChecksTheServerNotADestination(t *testing.T) {
	p := &fakeProvider{}
	h, log := newHub(t, nil, p) // no destinations at all -- this is the point
	h.Providers[notifyhub.TypeEmail] = p

	require.ErrorContains(t, h.SendSMTPTest(context.Background()), "From address", "nothing configured yet")

	require.NoError(t, notifyhub.SaveSettings(h.Path, notifyhub.Settings{
		RepeatSeconds: notifyhub.DefaultRepeatSeconds,
		SMTP:          notifyhub.SMTPSettings{Server: "smtp.example.com", From: "me@example.com"},
	}))

	require.NoError(t, h.SendSMTPTest(context.Background()))
	require.Len(t, p.got, 1)
	require.Equal(t, notifyhub.SMTPTestDestinationID, p.got[0].dest)
	require.Equal(t, "test", (*log)[0].Event)
	require.Equal(t, notifyhub.SMTPTestDestinationID, (*log)[0].Destination)

	p.failures = 1
	require.ErrorContains(t, h.SendSMTPTest(context.Background()), "Messages is not running")
}

// The privacy rule: whatever a producer knows, a message carries only counts, times and the source folder.
func TestMessagesNeverCarrySensitiveText(t *testing.T) {
	secrets := []string{"passport.pdf", "library/mail", "backup@fulcrum.local", "192.168.0.214", "dial tcp", "no route to host", "password"}

	events := []notifyhub.Event{
		{ID: notifyhub.EventHealth, Checks: []notifyhub.HealthCheck{notifyhub.CheckReadable, notifyhub.CheckRecent, notifyhub.CheckSkips, notifyhub.CheckSample}, Since: time.Now()},
		{ID: notifyhub.EventHealth, Recovered: true},
		{ID: notifyhub.EventFailed, Source: "/Users/me"},
		{ID: notifyhub.EventFailed, Source: "/Users/me", Recovered: true},
		{ID: notifyhub.EventSkipped, Source: "/Users/me", Skipped: 6, Files: 662141},
		{ID: notifyhub.EventSkipped, Source: "/Users/me", Recovered: true},
		{ID: notifyhub.EventDone, Source: "/Users/me", Files: 5, Elapsed: time.Second},
		{ID: notifyhub.EventMaint, Problem: notifyhub.ProblemRepoUnreachable, Since: time.Now()},
		{ID: notifyhub.EventMaint, Problem: notifyhub.ProblemMaintFailed},
		{ID: notifyhub.EventMaint, Recovered: true},
		{ID: notifyhub.EventMaint, Recovered: true, Problem: notifyhub.ProblemMaintFailed},
		{ID: notifyhub.EventWatchdog, Problem: notifyhub.ProblemServerDown, Since: time.Now()},
		{ID: notifyhub.EventWatchdog, Problem: notifyhub.ProblemStaleCheck},
		{ID: notifyhub.EventWatchdog, Recovered: true},
		{ID: notifyhub.EventWatchdog, Recovered: true, Problem: notifyhub.ProblemStaleCheck},
	}

	for _, e := range events {
		title, body := notifyhub.Render(e)
		require.NotEmpty(t, title)
		require.NotEmpty(t, body)

		for _, s := range secrets {
			require.NotContains(t, strings.ToLower(title+" "+body), s, "%v", e)
		}
	}
}

func TestRenderedText(t *testing.T) {
	_, body := notifyhub.Render(notifyhub.Event{ID: notifyhub.EventSkipped, Source: "/Users/me", Skipped: 6, Files: 662141})
	require.Equal(t, "/Users/me: finished with 6 skipped files of 662,141.", body)

	_, body = notifyhub.Render(notifyhub.Event{ID: notifyhub.EventSkipped, Source: "/a", Skipped: 1, Files: 999})
	require.Contains(t, body, "of 999.")

	_, body = notifyhub.Render(notifyhub.Event{ID: notifyhub.EventHealth, Checks: []notifyhub.HealthCheck{notifyhub.CheckRecent, notifyhub.CheckSkips}})
	require.Equal(t, "Problem: snapshots are out of date; too many files were skipped.", body)
}

func TestValidate(t *testing.T) {
	require.NoError(t, notifyhub.Validate(notifyhub.Defaults("+1 555 0100")))

	good := func() notifyhub.Destination { return notifyhub.NewDestination("a", notifyhub.TypeMac, "a", "") }
	bad := func(mod func(*notifyhub.Destination)) error {
		d := good()
		mod(&d)

		return notifyhub.Validate([]notifyhub.Destination{d})
	}

	require.NoError(t, bad(func(*notifyhub.Destination) {}))
	require.Error(t, bad(func(d *notifyhub.Destination) { d.ID = "" }))
	require.Error(t, notifyhub.Validate([]notifyhub.Destination{good(), good()}))
	require.Error(t, bad(func(d *notifyhub.Destination) { d.Type = "fax" }))
	require.Error(t, bad(func(d *notifyhub.Destination) { d.Type = notifyhub.TypeIMessage }))
	require.Error(t, bad(func(d *notifyhub.Destination) { d.Failures = []notifyhub.EventID{"done"} }))
	require.Error(t, bad(func(d *notifyhub.Destination) { d.Digest.Freq = "hourly" }))
	require.Error(t, bad(func(d *notifyhub.Destination) { d.Digest.Freq = "now" }), "now is no longer a digest frequency -- it's NotifyOnSuccess")
	require.Error(t, bad(func(d *notifyhub.Destination) { d.Digest = notifyhub.Digest{Freq: "daily", Time: "8am"} }))
	require.Error(t, bad(func(d *notifyhub.Destination) {
		d.Digest = notifyhub.Digest{Freq: "weekly", Weekday: 7, Time: "08:00"}
	}))
	require.Error(t, bad(func(d *notifyhub.Destination) { d.Digest = notifyhub.Digest{Freq: "monthly", DOM: 29, Time: "08:00"} }))
	require.NoError(t, bad(func(d *notifyhub.Destination) { d.Digest = notifyhub.Digest{Freq: "monthly", DOM: 0, Time: "23:55"} }))
	require.NoError(t, bad(func(d *notifyhub.Destination) { d.NotifyOnSuccess = true }), "an immediate success ping needs no validation")
}

func TestDefaultsAndFirstStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.json")

	require.NoError(t, notifyhub.EnsureDefaults(path, "+1 555 0100"))

	ds, err := notifyhub.Load(path)
	require.NoError(t, err)
	require.Len(t, ds, 2)
	require.Equal(t, "+1 555 0100", ds[1].Target)
	require.Equal(t, notifyhub.FailureEvents, ds[1].Failures)
	require.Equal(t, notifyhub.FreqOff, ds[1].Digest.Freq)

	// an existing file, even one the user emptied, is left alone
	require.NoError(t, notifyhub.Save(path, nil))
	require.NoError(t, notifyhub.EnsureDefaults(path, "+1 555 0100"))
	ds, err = notifyhub.Load(path)
	require.NoError(t, err)
	require.Empty(t, ds)
}

func TestFileFromTheFirstVersionIsUpgraded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.json")
	old := `{"destinations":[
	  {"id":"mac","type":"mac","name":"This Mac","events":{"failed":"now","health":"now","maint":"now","watchdog":"now"}},
	  {"id":"iphone","type":"imessage","name":"iPhone","target":"+1 555 0100","events":{"health":"now","skipped":"roll","failed":"now"},
	   "rollup":{"freq":"weekly","weekday":2,"time":"07:30"}}]}`
	require.NoError(t, os.WriteFile(path, []byte(old), 0o600))

	ds, err := notifyhub.Load(path)
	require.NoError(t, err)
	require.Equal(t, []notifyhub.EventID{"health", "failed", "maint", "watchdog"}, ds[0].Failures)
	require.Equal(t, notifyhub.FreqOff, ds[0].Digest.Freq)
	require.False(t, ds[0].NotifyOnSuccess)
	require.Equal(t, []notifyhub.EventID{"health", "failed", "skipped"}, ds[1].Failures)
	require.Equal(t, notifyhub.Digest{Freq: "weekly", Weekday: 2, Time: "07:30"}, ds[1].Digest, "a roll-up becomes the digest")
	require.False(t, ds[1].NotifyOnSuccess)
	require.NoError(t, notifyhub.Validate(ds))

	require.NoError(t, notifyhub.Upgrade(path))
	b, _ := os.ReadFile(path)
	require.NotContains(t, string(b), `"events"`)
	require.Contains(t, string(b), `"failures"`)

	again, err := notifyhub.Load(path)
	require.NoError(t, err)
	require.Equal(t, ds, again)
}

// TestFileFromTheSecondVersionIsUpgraded covers the live shape every deployed destinations file is actually
// in today: Failures plus one Success.Freq that could mean either "immediately, every snapshot" (now) or a
// periodic cadence. Loading it must split that one value into NotifyOnSuccess and Digest without changing
// what either destination actually gets sent.
func TestFileFromTheSecondVersionIsUpgraded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.json")
	old := `{"destinations":[
	  {"id":"mac","type":"mac","name":"This Mac","failures":["health","failed"],"success":{"freq":"now"}},
	  {"id":"email","type":"email","name":"Email","target":"me@example.com","failures":["failed"],
	   "success":{"freq":"weekly","weekday":2,"time":"07:30"}},
	  {"id":"off","type":"mac","name":"Off","failures":[],"success":{"freq":"off"}}]}`
	require.NoError(t, os.WriteFile(path, []byte(old), 0o600))

	ds, err := notifyhub.Load(path)
	require.NoError(t, err)
	require.True(t, ds[0].NotifyOnSuccess, `"now" becomes NotifyOnSuccess`)
	require.Equal(t, notifyhub.Digest{Freq: notifyhub.FreqOff}, ds[0].Digest)

	require.False(t, ds[1].NotifyOnSuccess)
	require.Equal(t, notifyhub.Digest{Freq: "weekly", Weekday: 2, Time: "07:30"}, ds[1].Digest)

	require.False(t, ds[2].NotifyOnSuccess)
	require.Equal(t, notifyhub.FreqOff, ds[2].Digest.Freq)
	require.NoError(t, notifyhub.Validate(ds))

	require.NoError(t, notifyhub.Upgrade(path))
	b, _ := os.ReadFile(path)
	require.NotContains(t, string(b), `"success"`)
	require.Contains(t, string(b), `"notifyOnSuccess"`)
	require.Contains(t, string(b), `"digest"`)

	again, err := notifyhub.Load(path)
	require.NoError(t, err)
	require.Equal(t, ds, again)
}

func TestEmailDestinationNeedsAnAddressAndKeepsItsFromOverride(t *testing.T) {
	d := notifyhub.NewDestination("e", notifyhub.TypeEmail, "Email", "")
	require.Error(t, notifyhub.Validate([]notifyhub.Destination{d}))

	d.Target = "someone-at-example"
	require.Error(t, notifyhub.Validate([]notifyhub.Destination{d}))

	d.Target = "me@example.com"
	require.NoError(t, notifyhub.Validate([]notifyhub.Destination{d}))

	d.From = "me@work.example"
	path := filepath.Join(t.TempDir(), "d.json")
	require.NoError(t, notifyhub.Save(path, []notifyhub.Destination{d}))

	got, err := notifyhub.Load(path)
	require.NoError(t, err)
	require.Equal(t, "me@work.example", got[0].From)

	// and an email destination hears what it chose, like any other
	p := &fakeProvider{}
	h, _ := newHub(t, []notifyhub.Destination{d}, p)
	h.Providers[notifyhub.TypeEmail] = p
	h.Emit(context.Background(), notifyhub.Event{ID: notifyhub.EventFailed, Source: "/Users/me"})
	h.Wait()
	require.Equal(t, []string{"e:Snapshot failed"}, p.titles())
}

func TestRepeatPeriodDefaultsPersistsAndIsValidated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.json")

	set, err := notifyhub.LoadSettings(path)
	require.NoError(t, err)
	require.Equal(t, 12*3600, set.RepeatSeconds, "no file: the default")

	require.NoError(t, notifyhub.SaveSettings(path, notifyhub.Settings{RepeatSeconds: 1800, Destinations: notifyhub.Defaults("")}))
	set, _ = notifyhub.LoadSettings(path)
	require.Equal(t, 1800, set.RepeatSeconds)

	// saving destinations alone keeps the period
	require.NoError(t, notifyhub.Save(path, nil))
	set, _ = notifyhub.LoadSettings(path)
	require.Equal(t, 1800, set.RepeatSeconds)

	// a file without the setting gets the default
	require.NoError(t, os.WriteFile(path, []byte(`{"destinations":[]}`), 0o600))
	set, _ = notifyhub.LoadSettings(path)
	require.Equal(t, 12*3600, set.RepeatSeconds)

	// a file from when the period was in hours keeps its value
	require.NoError(t, os.WriteFile(path, []byte(`{"repeatHours":6,"destinations":[]}`), 0o600))
	set, _ = notifyhub.LoadSettings(path)
	require.Equal(t, 6*3600, set.RepeatSeconds)

	require.NoError(t, notifyhub.ValidateSettings(notifyhub.Settings{RepeatSeconds: 60}))
	require.NoError(t, notifyhub.ValidateSettings(notifyhub.Settings{RepeatSeconds: 30 * 86400}))
	require.Error(t, notifyhub.ValidateSettings(notifyhub.Settings{RepeatSeconds: 59}))
	require.Error(t, notifyhub.ValidateSettings(notifyhub.Settings{RepeatSeconds: 0}))
	require.Error(t, notifyhub.ValidateSettings(notifyhub.Settings{RepeatSeconds: 30*86400 + 1}))
	require.Error(t, notifyhub.ValidateSettings(notifyhub.Settings{RepeatSeconds: 3600, Destinations: []notifyhub.Destination{{ID: ""}}}))
}
