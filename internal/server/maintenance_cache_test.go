package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/cache"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/testutil"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/content"
	"github.com/kopia/kopia/repo/content/index"
	"github.com/kopia/kopia/repo/maintenance"
)

func filesBelow(t *testing.T, dir string) int {
	t.Helper()

	n := 0

	_ = filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && fi.Name() != ".shards" {
			n++
		}

		return nil
	})

	return n
}

// Rewriting contents reads each one from storage. Run the way the server runs maintenance, it leaves no file data in
// the cache; run plainly, it does.
func TestMaintenanceRewriteLeavesNoFileDataInTheCache(t *testing.T) {
	for _, tc := range []struct {
		name     string
		bypass   bool
		wantData bool
	}{
		{"as the server runs it", true, false},
		{"without the bypass", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := testutil.TempDirectory(t)
			ctx, env, _ := manyFilesEnvWith(t, repotesting.Options{ConnectOptions: func(o *repo.ConnectOptions) {
				o.CachingOptions = content.CachingOptions{CacheDirectory: dir, ContentCacheSizeBytes: 100 << 20, MetadataCacheSizeBytes: 100 << 20}
			}})

			require.Zero(t, filesBelow(t, filepath.Join(dir, "contents")))

			if tc.bypass {
				ctx = cache.WithBypassFileData(ctx)
			}

			dw := env.RepositoryWriter.(repo.DirectRepositoryWriter)

			var ids []content.ID

			require.NoError(t, dw.ContentReader().IterateContents(ctx, content.IterateOptions{Range: index.AllNonPrefixedIDs}, func(ci content.Info) error {
				ids = append(ids, ci.ContentID)

				return nil
			}))
			require.NotEmpty(t, ids)

			_, err := maintenance.RewriteContents(ctx, dw, &maintenance.RewriteContentsOptions{ContentIDs: ids}, maintenance.SafetyNone)
			require.NoError(t, err)

			require.Equal(t, tc.wantData, filesBelow(t, filepath.Join(dir, "contents")) > 0, "file data in the cache")
		})
	}
}
