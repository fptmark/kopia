package taskstore_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

func TestReposStartsEmpty(t *testing.T) {
	s, _, _ := openStore(t)

	repos, err := s.Repos()
	require.NoError(t, err)
	require.Empty(t, repos)

	_, ok, err := s.GetRepo("default")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestAddRepoThenListAndGet(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Default", ConfigFile: "/a/repository.config"}))
	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "s3-offsite", DisplayName: "S3", ConfigFile: "/b/s3.config"}))

	repos, err := s.Repos()
	require.NoError(t, err)
	require.Equal(t, []taskstore.RegisteredRepo{
		{ID: "default", DisplayName: "Default", ConfigFile: "/a/repository.config"},
		{ID: "s3-offsite", DisplayName: "S3", ConfigFile: "/b/s3.config"},
	}, repos, "ordered by id")

	r, ok, err := s.GetRepo("s3-offsite")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "S3", r.DisplayName)
}

func TestAddRepoRejectsDuplicateID(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Default", ConfigFile: "/a/repository.config"}))
	require.ErrorIs(t, s.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Other", ConfigFile: "/b/other.config"}), taskstore.ErrRepoAlreadyRegistered)

	repos, err := s.Repos()
	require.NoError(t, err)
	require.Len(t, repos, 1, "the rejected duplicate must not have been inserted")
}

func TestAddRepoRejectsInvalidID(t *testing.T) {
	s, _, _ := openStore(t)

	for _, id := range []string{"", "has space", "has/slash", "has.dot"} {
		require.ErrorIsf(t, s.AddRepo(taskstore.RegisteredRepo{ID: id, DisplayName: "Name", ConfigFile: "/a/repository.config"}), taskstore.ErrInvalidRepoID, "id %q", id)
	}

	repos, err := s.Repos()
	require.NoError(t, err)
	require.Empty(t, repos)
}

func TestAddRepoRejectsEmptyDisplayName(t *testing.T) {
	s, _, _ := openStore(t)

	require.ErrorIs(t, s.AddRepo(taskstore.RegisteredRepo{ID: "default", ConfigFile: "/a/repository.config"}), taskstore.ErrInvalidDisplayName)

	repos, err := s.Repos()
	require.NoError(t, err)
	require.Empty(t, repos, "the rejected entry must not have been inserted")
}

func TestRemoveRepo(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Default", ConfigFile: "/a/repository.config"}))
	require.NoError(t, s.RemoveRepo("default"))

	repos, err := s.Repos()
	require.NoError(t, err)
	require.Empty(t, repos)

	// removing something already absent is a no-op, not an error
	require.NoError(t, s.RemoveRepo("never-existed"))
}

func TestUpdateRepoDisplayNameRenames(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Default", ConfigFile: "/a/repository.config"}))

	ok, err := s.UpdateRepoDisplayName("default", "Fulcrum NAS")
	require.NoError(t, err)
	require.True(t, ok)

	r, ok, err := s.GetRepo("default")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "Fulcrum NAS", r.DisplayName)
}

func TestUpdateRepoDisplayNameRejectsEmpty(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Default", ConfigFile: "/a/repository.config"}))

	ok, err := s.UpdateRepoDisplayName("default", "")
	require.ErrorIs(t, err, taskstore.ErrInvalidDisplayName)
	require.False(t, ok)

	r, _, err := s.GetRepo("default")
	require.NoError(t, err)
	require.Equal(t, "Default", r.DisplayName, "the rejected rename must not have been applied")
}

func TestUpdateRepoDisplayNameNoOpWhenUnregistered(t *testing.T) {
	s, _, _ := openStore(t)

	ok, err := s.UpdateRepoDisplayName("never-existed", "Something")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestSetRepoConfigData(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Default", ConfigFile: "/a/repository.config"}))

	r, ok, err := s.GetRepo("default")
	require.NoError(t, err)
	require.True(t, ok)
	require.Nil(t, r.ConfigData, "nothing backed up yet")

	require.NoError(t, s.SetRepoConfigData("default", []byte(`{"storage":"sftp"}`)))

	r, ok, err = s.GetRepo("default")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []byte(`{"storage":"sftp"}`), r.ConfigData)

	// a no-op (not an error) for an id that isn't registered
	require.NoError(t, s.SetRepoConfigData("never-existed", []byte("x")))
}
