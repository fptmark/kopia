package taskstore_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRetiredSourcesStartsEmpty(t *testing.T) {
	s, _, _ := openStore(t)

	retired, err := s.IsRetired("default", "me@host:/a")
	require.NoError(t, err)
	require.False(t, retired)
}

func TestRetireThenUnretire(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.Retire("default", "me@host:/a"))

	retired, err := s.IsRetired("default", "me@host:/a")
	require.NoError(t, err)
	require.True(t, retired)

	// a different repo or a different source is unaffected
	other, err := s.IsRetired("s3-offsite", "me@host:/a")
	require.NoError(t, err)
	require.False(t, other)

	require.NoError(t, s.Unretire("default", "me@host:/a"))

	retired, err = s.IsRetired("default", "me@host:/a")
	require.NoError(t, err)
	require.False(t, retired)
}

func TestRetireIsIdempotent(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.Retire("default", "me@host:/a"))
	require.NoError(t, s.Retire("default", "me@host:/a"))

	retired, err := s.IsRetired("default", "me@host:/a")
	require.NoError(t, err)
	require.True(t, retired)
}

func TestUnretireAbsentIsNoop(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.Unretire("default", "never-retired"))
}
