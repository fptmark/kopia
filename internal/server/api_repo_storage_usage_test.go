package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestStorageUsageStateIsPerRepo is Stage 3's own test for the storage-usage fix: two repos' in-flight
// calculation/cache state must never be visible to, or block, each other. Before this fix, all of this
// lived in five package-level globals shared by every connected repo -- confirmed concretely: repo A
// starting a ?refresh=true calculation made repo B's own refresh request silently skip (it saw the
// global "running" flag already true) and read back whatever the global cache held, possibly A's data
// mislabeled as B's.
func TestStorageUsageStateIsPerRepo(t *testing.T) {
	idA := "TestStorageUsageStateIsPerRepo-a"
	idB := "TestStorageUsageStateIsPerRepo-b"

	storageUsageMu.Lock()
	a := storageUsageStateLocked(idA)
	b := storageUsageStateLocked(idB)
	storageUsageMu.Unlock()

	require.NotSame(t, a, b, "two different ids must get two different state objects")

	storageUsageMu.Lock()
	a.running = true
	a.started = time.Now()
	a.err = "repo A's error"
	storageUsageMu.Unlock()

	storageUsageMu.Lock()
	gotB := storageUsageStateLocked(idB)
	storageUsageMu.Unlock()

	require.False(t, gotB.running, "repo B must not see repo A's in-flight calculation")
	require.True(t, gotB.started.IsZero())
	require.Empty(t, gotB.err, "repo B must not see repo A's error")

	storageUsageMu.Lock()
	gotA := storageUsageStateLocked(idA)
	storageUsageMu.Unlock()

	require.Same(t, a, gotA, "the same id must always get back the same state object")
	require.True(t, gotA.running)
}
