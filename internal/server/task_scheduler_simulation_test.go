package server

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/repo/manifest"
	"github.com/kopia/kopia/snapshot"
)

// This file is task_scheduler.go's counterpart to scheduler_simulation_test.go: driving the real
// taskScheduler across many rounds the way the live scheduler actually runs, instead of exercising
// Admit/Execute in isolation. A single Admit() call or a single Execute() call cannot catch a bug that
// only shows up in the interaction between a decision made in one round and state read back in a later
// one -- which is exactly where both real scheduling bugs this architecture replaced actually lived.
//
// Of scheduler_simulation_test.go's four scenarios, only two are genuinely about taskScheduler/Execute's
// own retry-cycle mechanics -- independent sources' retry cycles must not cross-contaminate, and a single
// source's Snapshot and Verify cycles must retry independently of each other. Those two are ported here.
// The other two (a source with no complete snapshot must not offer a Verify at all; a long sleep produces
// exactly one catch-up run, not a burst) are about WHAT GetFutureTasks admits and WHEN, based on the
// natural recurring schedule -- logic that doesn't exist yet in this dark-engine stage (GetFutureTasks is
// the next commit). Their ported equivalents belong with GetFutureTasks's own tests, once that logic is
// real, not stubbed in here ahead of it.

// simSource is one simulated source in a multi-round scenario, scripted the same way schedSimServer was:
// an attempt function per task kind that can be made to fail N times then succeed.
type simSource struct {
	repo, source string

	snapshotAttempt func(call int) error
	verifyAttempt   func(call int) error

	snapshotCalls int
	verifyCalls   int
}

// run dispatches by TaskType, the way the real run(task) eventually dispatches to
// runSnapshotTask/runVerifyTask/runMaintenanceTask -- scripted here instead of doing real work.
func (s *simSource) run(_ context.Context, task Task) (*snapshot.Manifest, error) {
	switch task.Type {
	case TaskSnapshot:
		s.snapshotCalls++

		if s.snapshotAttempt != nil {
			if err := s.snapshotAttempt(s.snapshotCalls); err != nil {
				return nil, err
			}
		}

		m := &snapshot.Manifest{}
		m.ID = manifest.ID(fmt.Sprintf("%s-snap-%d", s.source, s.snapshotCalls))

		return m, nil
	case TaskVerify:
		s.verifyCalls++

		if s.verifyAttempt == nil {
			return nil, nil
		}

		return nil, s.verifyAttempt(s.verifyCalls)
	default:
		return nil, nil
	}
}

// simRun returns a taskSchedulerDeps.run that dispatches each Task to the simSource matching its Source,
// the way a single shared taskScheduler must route many sources' attempts through one injected run.
func simRun(sources ...*simSource) func(context.Context, Task) (*snapshot.Manifest, error) {
	bySource := map[string]*simSource{}
	for _, s := range sources {
		bySource[s.source] = s
	}

	return func(ctx context.Context, task Task) (*snapshot.Manifest, error) {
		s, ok := bySource[task.Source]
		if !ok {
			return nil, errors.Errorf("no simSource for %q", task.Source)
		}

		return s.run(ctx, task)
	}
}

// failTimes (fails the first n calls, then succeeds) is defined once, in scheduler_simulation_test.go,
// and reused here.

// driveTaskRounds repeatedly finds the single earliest entry in s.queue, jumps the clock to its
// NextExecutionTime (no real waiting -- the same deliberate stand-in driveRounds used for sourceManager;
// internal/scheduler's own tests already cover the real sleepable.Timer on its own), pops it directly
// into readyTasks, and calls Execute() synchronously. This is ExecuteTask's drain-one-due-batch-and-spawn
// behavior inlined to a single deterministic step per round (ExecuteTask's own goroutine-spawning
// mechanics are already covered directly by TestExecuteTaskDrainsDueIntoReadyAndRuns) so a multi-round
// scenario needs no goroutine/channel synchronization between rounds.
func driveTaskRounds(t *testing.T, s *taskScheduler, rounds int) {
	t.Helper()

	for round := range rounds {
		s.mu.Lock()

		var (
			earliestKey taskKey
			earliest    Task
			found       bool
		)

		for k, task := range s.queue {
			if !found || task.NextExecutionTime.Before(earliest.NextExecutionTime) {
				earliestKey, earliest, found = k, task, true
			}
		}

		require.True(t, found, "round %d: nothing queued at all", round)

		delete(s.queue, earliestKey)
		s.readyTasks = append(s.readyTasks, earliest)

		s.mu.Unlock()

		advanceClock(t, earliest.NextExecutionTime)

		s.Execute()
	}
}

// oftenTask builds a classified Task whose own schedule period is well under the default 1-hour
// threshold, so it gets only the quick retry burst -- "often" tier, same as scheduler_simulation_test.go's
// hourly sources.
func oftenTask(repo, source string, typ TaskType, at time.Time) Task {
	task := Task{Repo: repo, Source: source, Type: typ, Origin: OriginScheduled, NextExecutionTime: at}
	if typ == TaskVerify {
		task.Param = map[string]string{"snapshotID": "whatever-was-last-complete"}
	}

	classify(&task, testRetryTierSettings(), func() (time.Duration, bool) { return time.Hour, true })

	return task
}

func TestTaskSchedulerSimulationIndependentSourcesDoNotCrossContaminate(t *testing.T) {
	t0 := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, t0)

	flaky := &simSource{repo: "r", source: "flaky", snapshotAttempt: failTimes(2)}
	clean := &simSource{repo: "r", source: "clean", snapshotAttempt: failTimes(0)}

	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{run: simRun(flaky, clean)})
	s.Admit([]Task{
		oftenTask("r", "flaky", TaskSnapshot, t0),
		oftenTask("r", "clean", TaskSnapshot, t0),
	})

	// clean succeeds its first round; flaky needs its own 2 retry rounds plus the success -- 4 rounds
	// covers both in full, the same round count the old sourceManager-level test used.
	driveTaskRounds(t, s, 4)

	require.Equal(t, 3, flaky.snapshotCalls, "2 failures then a success, driven across its own retry rounds")
	require.Equal(t, 1, clean.snapshotCalls, "a clean, unrelated source must not be re-triggered by another source's retries")
}

func TestTaskSchedulerSimulationSnapshotAndVerifyRetryIndependently(t *testing.T) {
	t0 := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, t0)

	src := &simSource{repo: "r", source: "src", snapshotAttempt: failTimes(1), verifyAttempt: failTimes(2)}

	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{run: simRun(src)})
	s.Admit([]Task{
		oftenTask("r", "src", TaskSnapshot, t0),
		// Due well after the snapshot's own retry cycle can possibly finish (quick retries are 1 minute
		// apart, at most 3 of them by default), so the earliest-wins driver always resolves the snapshot
		// cycle first, exactly like the old hourly-snapshot/half-hourly-verify scenario's natural ordering.
		oftenTask("r", "src", TaskVerify, t0.Add(10*time.Minute)),
	})

	// snapshot: 1 failure + 1 success = 2 calls. verify: 2 failures + 1 success = 3 calls. 5 rounds covers
	// both cycles in full, the same round count the old sourceManager-level test used.
	driveTaskRounds(t, s, 5)

	require.Equal(t, 2, src.snapshotCalls)
	require.Equal(t, 3, src.verifyCalls)
}
