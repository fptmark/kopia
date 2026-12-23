// Package notifyhub delivers notifications about backups to the destinations the user configured.
//
// Producers describe what happened with a typed Event. The only free text an Event can carry is the source
// folder of a snapshot; everything else is a fixed set of codes, so a message can never contain a file name,
// an error text or a host name.
package notifyhub

import "time"

// EventID names a kind of event.
type EventID string

// Failure events are what a destination's failure types select; EventDone is a completed snapshot, which
// the success setting of a destination controls.
const (
	EventHealth       EventID = "health"
	EventFailed       EventID = "failed"
	EventVerifyFailed EventID = "verify-failed"
	EventSkipped      EventID = "skipped"
	EventMaint        EventID = "maint"
	EventWatchdog     EventID = "watchdog"
	EventDone         EventID = "done"
)

// FailureEvents lists the failure types in display order.
var FailureEvents = []EventID{EventHealth, EventFailed, EventVerifyFailed, EventSkipped, EventMaint, EventWatchdog} //nolint:gochecknoglobals

// HealthCheck identifies a failing health check without carrying any of its detail text.
type HealthCheck int

// Health checks.
const (
	CheckReadable HealthCheck = iota + 1
	CheckRecent
	CheckSkips
	CheckSample
	CheckFailing
)

// HealthProblem is one failing health check with the sources it is about and why each fails it.
type HealthProblem struct {
	Check HealthCheck
	Items []HealthItem
}

// HealthItem is one source's reason; Source is empty when the failure isn't about a particular folder.
type HealthItem struct {
	Source string
	Reason string
}

// Problem is a fixed code for a failure of the backup system itself.
type Problem string

// Problems.
const (
	ProblemRepoUnreachable Problem = "repo-unreachable"
	ProblemMaintFailed     Problem = "maint-failed"
	ProblemServerDown      Problem = "server-down"
	ProblemStaleCheck      Problem = "stale-check"
)

// Event is something that happened. Only the fields of its kind are used.
type Event struct {
	ID EventID

	// RepoID is which connected repo this came from -- the audit log's own display, delivery,
	// repeat-suppression, and the digest all stay keyed/shared the same way regardless (every connected
	// repo shares one), but TargetName (below) is resolved from this for the message body itself.
	RepoID string

	// TargetName is RepoID's display name, resolved by the caller before constructing the event (Render
	// has no registry lookup of its own) -- shown in the failed/verify-failed message body so it's clear
	// which target broke now that one source can have several. Empty if the caller couldn't resolve it.
	TargetName string

	// Reason is why a failed/verify-failed event happened -- the attempt's own error text (set by
	// emitTaskOutcome right before the event is emitted, from the error executeScheduledTask's caller
	// returned), shown in the message body alongside TargetName. Empty for events that aren't a bare task
	// failure (health, maint, watchdog already carry their own Problem-specific wording).
	Reason string

	// Source is the folder a snapshot was taken of (failed, verify-failed, skipped, done).
	Source string
	// Files and Skipped are counts (skipped, done).
	Files, Skipped int64
	// Elapsed is how long a snapshot took (done).
	Elapsed time.Duration
	// Checks are the failing health checks (health).
	Checks []HealthCheck
	// Problems say, for each failing check, which sources and why (health). The message lists them.
	Problems []HealthProblem
	// Problem is the failure (maint, watchdog).
	Problem Problem
	// Since is when the problem started (health, maint, watchdog, and failed or skipped once the problem is over).
	Since time.Time
	// Recovered reports the end of a problem (health, maint, watchdog, and failed or skipped once the problem is over).
	Recovered bool
}
