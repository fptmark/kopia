package server

import (
	"context"
	"testing"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/mount"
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
