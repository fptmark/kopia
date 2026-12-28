package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/mount"
	"github.com/kopia/kopia/repo/object"
)

func TestMountFallsBackToWebDAVWhenFUSEIsMissing(t *testing.T) {
	var tried []bool

	fuseMissing := func(_ context.Context, _ fs.Directory, _ string, o mount.Options) (mount.Controller, error) {
		tried = append(tried, o.PreferWebDAV)

		if !o.PreferWebDAV {
			return nil, errors.New("no FUSE mount utility found")
		}

		return nil, nil
	}

	_, err := mountWithFallback(context.Background(), nil, fuseMissing)
	require.NoError(t, err)
	require.Equal(t, []bool{false, true}, tried, "FUSE first, then WebDAV")

	tried = nil
	works := func(_ context.Context, _ fs.Directory, _ string, o mount.Options) (mount.Controller, error) {
		tried = append(tried, o.PreferWebDAV)

		return nil, nil
	}

	_, err = mountWithFallback(context.Background(), nil, works)
	require.NoError(t, err)
	require.Equal(t, []bool{false}, tried, "no fallback when FUSE works")

	neither := func(_ context.Context, _ fs.Directory, _ string, o mount.Options) (mount.Controller, error) {
		if o.PreferWebDAV {
			return nil, errors.New("mount_webdav failed")
		}

		return nil, errors.New("no FUSE mount utility found")
	}

	_, err = mountWithFallback(context.Background(), nil, neither)
	require.ErrorContains(t, err, "no FUSE mount utility found")
	require.ErrorContains(t, err, "mount_webdav failed")
}

type pathMount struct{ path string }

func (p pathMount) Unmount(context.Context) error { return nil }
func (p pathMount) MountPath() string             { return p.path }
func (p pathMount) Done() <-chan struct{}         { return nil }

func TestOpeningAMountShowsOnlyAPathTheServerMounted(t *testing.T) {
	oid, err := object.ParseID("kabcdef0123456789abcdef0123456789")
	require.NoError(t, err)

	s := &Server{repos: map[string]*connectedRepo{"r1": {mounts: map[object.ID]mount.Controller{oid: pathMount{"/mnt/snap"}}}}}

	var opened []string

	old := openFolder
	openFolder = func(p string) error { opened = append(opened, p); return nil }

	defer func() { openFolder = old }()

	req := func(id string) requestContext {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/mounts/"+id+"/open", nil)

		return requestContext{srv: s, repoID: "r1", req: mux.SetURLVars(r, map[string]string{"rootObjectID": id})}
	}

	_, apiErr := handleMountOpen(context.Background(), req(oid.String()))
	require.Nil(t, apiErr)
	require.Equal(t, []string{"/mnt/snap"}, opened)

	_, apiErr = handleMountOpen(context.Background(), req("kffff0000"))
	require.NotNil(t, apiErr, "a snapshot that is not mounted is not opened")
	require.Len(t, opened, 1)
}
