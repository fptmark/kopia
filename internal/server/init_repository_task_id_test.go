package server

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestInitRepositoryTaskIDIsPerRepo is Stage 3's own test for the initRepositoryTaskID fix. Before this
// fix, the field was a single string shared by every connected repo: two concurrent InitRepositoryAsync
// calls for two different ids last-writer-wins into it, and whichever one's task finished first cleared
// it to "" out from under the other's still-running connect -- a status poll for the other id would then
// report the wrong task id, or none at all.
func TestInitRepositoryTaskIDIsPerRepo(t *testing.T) {
	s := &Server{initRepositoryTaskID: map[string]string{}}

	const (
		idA = "repo-a"
		idB = "repo-b"
	)

	s.setInitRepositoryTaskID(idA, "task-a")
	s.setInitRepositoryTaskID(idB, "task-b")

	require.Equal(t, "task-a", s.getInitRepositoryTaskID(idA))
	require.Equal(t, "task-b", s.getInitRepositoryTaskID(idB))

	// repo B's async connect finishes (InitRepositoryAsync's defer clears its own id only).
	s.setInitRepositoryTaskID(idB, "")

	require.Equal(t, "task-a", s.getInitRepositoryTaskID(idA), "clearing repo B's task id must not affect repo A's, still in progress")
	require.Empty(t, s.getInitRepositoryTaskID(idB))

	// an id nothing has ever written for reports empty, not a panic on a nil map.
	require.Empty(t, s.getInitRepositoryTaskID("never-connected"))
}
