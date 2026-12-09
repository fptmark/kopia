package taskstore_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetStateMissingKey(t *testing.T) {
	s, _, _ := openStore(t)

	value, ok, err := s.GetState("ui_preferences")
	require.NoError(t, err)
	require.False(t, ok)
	require.Nil(t, value)
}

func TestSetStateThenGet(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.SetState("ui_preferences", []byte(`{"theme":"dark"}`)))

	value, ok, err := s.GetState("ui_preferences")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, `{"theme":"dark"}`, string(value))
}

func TestSetStateOverwrites(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.SetState("ui_preferences", []byte(`{"theme":"dark"}`)))
	require.NoError(t, s.SetState("ui_preferences", []byte(`{"theme":"light"}`)))

	value, ok, err := s.GetState("ui_preferences")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, `{"theme":"light"}`, string(value))
}

func TestSetStateKeysAreIndependent(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.SetState("ui_preferences", []byte(`{"theme":"dark"}`)))
	require.NoError(t, s.SetState("exclusion_rules", []byte(`{"global":[]}`)))

	v1, _, err := s.GetState("ui_preferences")
	require.NoError(t, err)
	v2, _, err := s.GetState("exclusion_rules")
	require.NoError(t, err)

	require.Equal(t, `{"theme":"dark"}`, string(v1))
	require.Equal(t, `{"global":[]}`, string(v2))
}
