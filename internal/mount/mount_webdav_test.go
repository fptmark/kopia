package mount

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/webdav"
)

func TestAPropfindForTheWholeTreeOnlyReadsOneLevel(t *testing.T) {
	fsys := webdav.NewMemFS()
	require.NoError(t, fsys.Mkdir(t.Context(), "/a", 0o755))
	require.NoError(t, fsys.Mkdir(t.Context(), "/a/b", 0o755))
	require.NoError(t, fsys.Mkdir(t.Context(), "/a/b/deep", 0o755))

	srv := httptest.NewServer(limitPropfindDepth(&webdav.Handler{FileSystem: fsys, LockSystem: webdav.NewMemLS()}))
	defer srv.Close()

	for _, depth := range []string{"infinity", "Infinity", ""} {
		req, err := http.NewRequestWithContext(t.Context(), "PROPFIND", srv.URL+"/a", strings.NewReader(""))
		require.NoError(t, err)

		if depth != "" {
			req.Header.Set("Depth", depth)
		}

		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)

		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())

		require.Contains(t, string(body), "/a/b", "depth %q: the children are listed", depth)
		require.NotContains(t, string(body), "deep", "depth %q: the grandchildren are not", depth)
	}
}
