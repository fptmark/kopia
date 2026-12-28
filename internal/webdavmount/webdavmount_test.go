package webdavmount

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/fs/virtualfs"
)

func TestAFolderAlreadyFoundIsNotReadAgain(t *testing.T) {
	leaf := virtualfs.NewStaticDirectory("leaf", nil)
	mid := virtualfs.NewStaticDirectory("mid", []fs.Entry{leaf})
	root := virtualfs.NewStaticDirectory("root", []fs.Entry{mid})

	w := WebDAVFS(root).(*webdavFS) //nolint:forcetypeassert

	first, err := w.findEntry(t.Context(), "/mid/leaf")
	require.NoError(t, err)

	second, err := w.findEntry(t.Context(), "/mid/leaf/")
	require.NoError(t, err)
	require.Same(t, first, second, "the second lookup reuses the entry")

	_, err = w.findEntry(t.Context(), "/mid/missing")
	require.Error(t, err)

	top, err := w.findEntry(t.Context(), "/")
	require.NoError(t, err)
	require.Same(t, root, top)
}
