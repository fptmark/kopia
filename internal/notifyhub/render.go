package notifyhub

import (
	"fmt"
	"strings"
	"time"
)

var checkLabels = map[HealthCheck]string{ //nolint:gochecknoglobals
	CheckReadable: "snapshots cannot be read",
	CheckRecent:   "snapshots are out of date",
	CheckSkips:    "too many files were skipped",
	CheckSample:   "stored data failed verification",
	CheckFailing:  "snapshots are failing",
}

// maxProblemLines caps how many sources one check lists, so one bad day does not become a very long message.
const maxProblemLines = 10

// Render returns the title and text of an event. It is the single place messages are written.
func Render(e Event) (title, body string) {
	switch e.ID {
	case EventHealth:
		return renderHealth(e)
	case EventFailed:
		if e.Recovered {
			return "Snapshot works again", fmt.Sprintf("%v%v was backed up.", e.Source, targetSuffix(e))
		}

		return "Snapshot failed", fmt.Sprintf("%v%v could not be backed up%v.", e.Source, targetSuffix(e), reasonSuffix(e))
	case EventVerifyFailed:
		if e.Recovered {
			return "Verify works again", fmt.Sprintf("%v%v was verified.", e.Source, targetSuffix(e))
		}

		return "Verify failed", fmt.Sprintf("%v%v could not be verified%v.", e.Source, targetSuffix(e), reasonSuffix(e))
	case EventSkipped:
		if e.Recovered {
			return "No more skipped files", fmt.Sprintf("%v finished with no skipped files.", e.Source)
		}

		return "Files skipped", fmt.Sprintf("%v: finished with %v skipped files of %v.", e.Source, number(e.Skipped), number(e.Files))
	case EventDone:
		return "Snapshot completed", fmt.Sprintf("%v: %v files, %v skipped, %v.", e.Source, number(e.Files), number(e.Skipped), e.Elapsed.Round(time.Second))
	case EventMaint:
		return renderMaint(e)
	case EventWatchdog:
		return renderWatchdog(e)
	}

	return "Backup notice", "Something happened that needs a look."
}

// TestMessage is what the "send a test message" button sends.
func TestMessage() (title, body string) {
	return "Backup test message", "This is a test of the backup alerts."
}

func renderHealth(e Event) (title, body string) {
	if e.Recovered {
		return "Backup is healthy again", "All backup health checks pass."
	}

	var parts []string

	for _, c := range e.Checks {
		if l, ok := checkLabels[c]; ok {
			parts = append(parts, l)
		}
	}

	text := "a check failed"
	if len(parts) > 0 {
		text = strings.Join(parts, "; ")
	}

	// without per-source detail (an older event, or checks that are not about folders) the one-line form stays
	var lines []string

	for _, p := range e.Problems {
		label, ok := checkLabels[p.Check]
		if !ok || len(p.Items) == 0 {
			continue
		}

		lines = append(lines, "", capitalize(label)+":")

		for i, it := range p.Items {
			if i == maxProblemLines {
				lines = append(lines, fmt.Sprintf("  …and %d more", len(p.Items)-maxProblemLines))
				break
			}

			if it.Source == "" {
				lines = append(lines, "  - "+it.Reason)
			} else {
				lines = append(lines, "  - "+it.Source+": "+it.Reason)
			}
		}
	}

	if len(lines) == 0 {
		return "Backup problem", fmt.Sprintf("Problem%v%v: %v.", since(e.Since), targetOn(e), text)
	}

	return "Backup problem", fmt.Sprintf("Problem%v%v.", since(e.Since), targetOn(e)) + strings.Join(append([]string{""}, lines...), "\n")
}

// targetOn is " on NAS" for an event that carries a target name, "" otherwise.
func targetOn(e Event) string {
	if e.TargetName == "" {
		return ""
	}

	return " on " + e.TargetName
}

func capitalize(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}

func renderMaint(e Event) (title, body string) {
	if e.Recovered {
		if e.Problem == ProblemMaintFailed {
			return "Maintenance works again", "Repository maintenance completed."
		}

		return "Repository is reachable again", "Backups can reach the repository."
	}

	if e.Problem == ProblemMaintFailed {
		return "Repository maintenance failed", "Maintenance did not complete."
	}

	return "Repository problem", fmt.Sprintf("Backups cannot reach the repository%v.", since(e.Since))
}

func renderWatchdog(e Event) (title, body string) {
	if e.Recovered {
		if e.Problem == ProblemStaleCheck {
			return "Backup checks are current again", "A full backup check has completed."
		}

		return "Backup server is running again", "The backup server answers."
	}

	if e.Problem == ProblemStaleCheck {
		return "Backup checks are overdue", "No full backup check for over 26 hours."
	}

	return "Backup server is not running", fmt.Sprintf("Not running%v.", since(e.Since))
}

// targetSuffix is " (NAS)" when e carries a resolved target display name, "" otherwise (a single-target
// setup, or the caller couldn't resolve one) -- so a source with only ever one target reads exactly as it
// always did, and one with several says which one broke.
func targetSuffix(e Event) string {
	if e.TargetName == "" {
		return ""
	}

	return fmt.Sprintf(" (%v)", e.TargetName)
}

// reasonSuffix is ": <reason>" when e carries the attempt's own error text, "" otherwise.
func reasonSuffix(e Event) string {
	if e.Reason == "" {
		return ""
	}

	return ": " + e.Reason
}

func since(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return " since " + t.Local().Format("3:04 PM")
}

// number formats a count with thousands separators.
func number(n int64) string {
	s := fmt.Sprint(n)

	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}

	return s
}

// Message is a rendered title and text.
type Message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// SampleImmediate renders the messages a destination would receive as events happen, using the given source
// folder and sample counts, so the settings page can show them before anything goes wrong.
func SampleImmediate(d Destination, source string) []Message {
	at := func(h, m int) time.Time { return time.Date(2000, 1, 1, h, m, 0, 0, time.Local) }

	samples := map[EventID][]Event{
		EventHealth: {
			{ID: EventHealth, Checks: []HealthCheck{CheckRecent}, TargetName: "NAS", Since: at(10, 12), Problems: []HealthProblem{{
				Check: CheckRecent,
				Items: []HealthItem{{Source: source, Reason: "newest snapshot is 3 h old, expected within 2 h; the last attempt failed: no response from storage for 30s"}},
			}}},
			{ID: EventHealth, Recovered: true},
		},
		EventFailed: {
			{ID: EventFailed, Source: source, TargetName: "S3", Reason: "no response from storage for 30s"},
			{ID: EventFailed, Source: source, TargetName: "S3", Recovered: true},
		},
		EventVerifyFailed: {
			{ID: EventVerifyFailed, Source: source, TargetName: "S3", Reason: "object not found"},
			{ID: EventVerifyFailed, Source: source, TargetName: "S3", Recovered: true},
		},
		EventSkipped: {{ID: EventSkipped, Source: source, Skipped: 6, Files: 662141}},
		EventMaint: {
			{ID: EventMaint, Problem: ProblemRepoUnreachable, Since: at(10, 7)},
			{ID: EventMaint, Problem: ProblemMaintFailed},
		},
		EventWatchdog: {
			{ID: EventWatchdog, Problem: ProblemServerDown, Since: at(10, 40)},
			{ID: EventWatchdog, Problem: ProblemStaleCheck},
		},
	}

	out := []Message{}

	for _, id := range FailureEvents {
		// the watchdog is not running yet, so it is not previewed either
		if !d.HearsFailure(id) || id == EventWatchdog {
			continue
		}

		for _, e := range samples[id] {
			t, b := Render(e)
			out = append(out, Message{Title: t, Body: b})
		}
	}

	if d.NotifyOnSuccess {
		t, b := Render(Event{ID: EventDone, Source: source, Files: 662141, Elapsed: 16 * time.Second})
		out = append(out, Message{Title: t, Body: b})
	}

	return out
}
