package taskstore_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

func TestPolicyTemplatesStartEmpty(t *testing.T) {
	s, _, _ := openStore(t)

	templates, err := s.PolicyTemplates()
	require.NoError(t, err)
	require.Empty(t, templates)

	_, ok, err := s.GetPolicyTemplate(taskstore.PolicyTemplateGlobal, "")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestSetPolicyTemplateThenGetAndList(t *testing.T) {
	s, _, _ := openStore(t)

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	require.NoError(t, s.SetPolicyTemplate(taskstore.PolicyTemplateGlobal, "", []byte(`{"a":1}`), now))
	require.NoError(t, s.SetPolicyTemplate(taskstore.PolicyTemplateSource, "/home", []byte(`{"b":2}`), now))
	require.NoError(t, s.SetPolicyTemplate(taskstore.PolicyTemplateTarget, "s3", []byte(`{"c":3}`), now))

	g, ok, err := s.GetPolicyTemplate(taskstore.PolicyTemplateGlobal, "")
	require.NoError(t, err)
	require.True(t, ok)
	require.JSONEq(t, `{"a":1}`, string(g.PolicyJSON))
	require.True(t, now.Equal(g.UpdatedAt))

	templates, err := s.PolicyTemplates()
	require.NoError(t, err)
	require.Len(t, templates, 3)

	// a later Set on the same (level, key) replaces, not duplicates
	later := now.Add(time.Hour)
	require.NoError(t, s.SetPolicyTemplate(taskstore.PolicyTemplateGlobal, "", []byte(`{"a":2}`), later))

	templates, err = s.PolicyTemplates()
	require.NoError(t, err)
	require.Len(t, templates, 3)

	g, ok, err = s.GetPolicyTemplate(taskstore.PolicyTemplateGlobal, "")
	require.NoError(t, err)
	require.True(t, ok)
	require.JSONEq(t, `{"a":2}`, string(g.PolicyJSON))
	require.True(t, later.Equal(g.UpdatedAt))
}

func TestRemovePolicyTemplate(t *testing.T) {
	s, _, _ := openStore(t)

	now := time.Now()

	require.NoError(t, s.SetPolicyTemplate(taskstore.PolicyTemplateSource, "/home", []byte(`{}`), now))
	require.NoError(t, s.RemovePolicyTemplate(taskstore.PolicyTemplateSource, "/home"))

	_, ok, err := s.GetPolicyTemplate(taskstore.PolicyTemplateSource, "/home")
	require.NoError(t, err)
	require.False(t, ok)

	// removing something already absent is a no-op, not an error
	require.NoError(t, s.RemovePolicyTemplate(taskstore.PolicyTemplateSource, "/home"))
}
