package taskstore_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/snapshot"
)

func TestKnownSourcesStartsEmpty(t *testing.T) {
	s, _, _ := openStore(t)

	known, err := s.KnownSources()
	require.NoError(t, err)
	require.Empty(t, known)
}

func TestRememberThenForgetSource(t *testing.T) {
	s, _, _ := openStore(t)

	src := snapshot.SourceInfo{UserName: "me", Host: "host", Path: "/a"}

	require.NoError(t, s.RememberSource(src))

	known, err := s.KnownSources()
	require.NoError(t, err)
	require.Equal(t, []snapshot.SourceInfo{src}, known)

	require.NoError(t, s.ForgetSource(src))

	known, err = s.KnownSources()
	require.NoError(t, err)
	require.Empty(t, known)
}

func TestRememberSourceIsIdempotent(t *testing.T) {
	s, _, _ := openStore(t)

	src := snapshot.SourceInfo{UserName: "me", Host: "host", Path: "/a"}

	require.NoError(t, s.RememberSource(src))
	require.NoError(t, s.RememberSource(src))

	known, err := s.KnownSources()
	require.NoError(t, err)
	require.Len(t, known, 1)
}

func TestForgetAbsentSourceIsNoop(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.ForgetSource(snapshot.SourceInfo{UserName: "me", Host: "host", Path: "/never-remembered"}))
}

func TestForgetOneSourceLeavesOthers(t *testing.T) {
	s, _, _ := openStore(t)

	a := snapshot.SourceInfo{UserName: "me", Host: "host", Path: "/a"}
	b := snapshot.SourceInfo{UserName: "me", Host: "host", Path: "/b"}

	require.NoError(t, s.RememberSource(a))
	require.NoError(t, s.RememberSource(b))
	require.NoError(t, s.ForgetSource(a))

	known, err := s.KnownSources()
	require.NoError(t, err)
	require.Equal(t, []snapshot.SourceInfo{b}, known)
}
