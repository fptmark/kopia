package uitask_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/uitask"
)

// TestSourceMatches exercises the description-prefix matching taskstore's SQL predicate mirrors exactly
// (see taskstore.ListTasks's Source filter), since both must agree on what "names this source" means.
func TestSourceMatches(t *testing.T) {
	const src = "alice@host:/data"

	cases := []struct {
		name        string
		kind, desc  string
		filter      string
		wantMatches bool
	}{
		{"empty filter always matches", "Snapshot", src + " at 2026-10-01T12:00:00Z", "", true},
		{"snapshot exact source", "Snapshot", src + " at 2026-10-01T12:00:00Z", src, true},
		{"snapshot different source", "Snapshot", "alice@host:/other at 2026-10-01T12:00:00Z", src, false},
		{"snapshot path-only prefix collision", "Snapshot", "alice@host:/data2 at 2026-10-01T12:00:00Z", src, false},
		{"verify names the path", "Verify", "Verify snapshot of /data from 2026-10-01 12:00 (data it added)", src, true},
		{"verify different path", "Verify", "Verify snapshot of /other from 2026-10-01 12:00 (data it added)", src, false},
		{"maintenance never matches", "Maintenance", "Periodic maintenance (quick)", src, false},
		{"health check never matches", "Verify", "Backup health check (problem found)", src, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.wantMatches, uitask.SourceMatches(tc.filter, tc.kind, tc.desc))
		})
	}
}
