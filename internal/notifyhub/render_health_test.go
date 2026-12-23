package notifyhub

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHealthMessageNamesTheTargetTheFoldersAndWhy(t *testing.T) {
	e := Event{
		ID: EventHealth, Checks: []HealthCheck{CheckRecent, CheckFailing}, TargetName: "NAS",
		Since: time.Date(2026, 12, 23, 7, 59, 0, 0, time.Local),
		Problems: []HealthProblem{
			{Check: CheckRecent, Items: []HealthItem{
				{Source: "/Users/me/Downloads", Reason: "newest snapshot is 3 h old, expected within 2 h"},
				{Source: "/Users/me/Documents", Reason: "newest snapshot is 5 h old, expected within 2 h; the last attempt failed: no response from storage"},
			}},
			{Check: CheckFailing, Items: []HealthItem{{Reason: "something not about a folder"}}},
		},
	}

	title, body := Render(e)
	require.Equal(t, "Backup problem", title)
	require.Equal(t, strings.Join([]string{
		"Problem since 7:59 AM on NAS.",
		"",
		"Snapshots are out of date:",
		"  - /Users/me/Downloads: newest snapshot is 3 h old, expected within 2 h",
		"  - /Users/me/Documents: newest snapshot is 5 h old, expected within 2 h; the last attempt failed: no response from storage",
		"",
		"Snapshots are failing:",
		"  - something not about a folder",
	}, "\n"), body)
}

func TestHealthMessageCapsALongList(t *testing.T) {
	var items []HealthItem
	for range 14 {
		items = append(items, HealthItem{Source: "/s", Reason: "old"})
	}

	_, body := Render(Event{ID: EventHealth, Problems: []HealthProblem{{Check: CheckRecent, Items: items}}})
	require.Equal(t, 10, strings.Count(body, "  - /s: old"))
	require.Contains(t, body, "…and 4 more")
}

func TestHealthMessageWithoutDetailKeepsTheOneLineForm(t *testing.T) {
	_, body := Render(Event{ID: EventHealth, Checks: []HealthCheck{CheckRecent}})
	require.Equal(t, "Problem: snapshots are out of date.", body)
}

func TestANewlyFailingFolderIsNewsButADriftingAgeIsNot(t *testing.T) {
	one := Event{ID: EventHealth, Checks: []HealthCheck{CheckRecent}, Problems: []HealthProblem{{Check: CheckRecent, Items: []HealthItem{{Source: "/a", Reason: "3 h old"}}}}}
	older := Event{ID: EventHealth, Checks: []HealthCheck{CheckRecent}, Problems: []HealthProblem{{Check: CheckRecent, Items: []HealthItem{{Source: "/a", Reason: "4 h old"}}}}}
	two := Event{ID: EventHealth, Checks: []HealthCheck{CheckRecent}, Problems: []HealthProblem{{Check: CheckRecent, Items: []HealthItem{{Source: "/a"}, {Source: "/b"}}}}}

	require.Equal(t, failureDetail(one), failureDetail(older))
	require.NotEqual(t, failureDetail(one), failureDetail(two))
}
