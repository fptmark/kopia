package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

func TestDatabasesListAndActions(t *testing.T) {
	s, _, dir := newHistoryServer(t)
	s.options.ConfigBackupFile = filepath.Join(dir, "config.backup.sqlite")
	require.NoError(t, os.WriteFile(s.options.ConfigBackupFile, []byte("12345"), 0o600))

	rc := requestContext{srv: s, req: httptest.NewRequest(http.MethodGet, "/api/v1/databases", nil)}

	out, apiErr := handleDatabasesList(context.Background(), rc)
	require.Nil(t, apiErr)

	dbs := out.(databasesResponse).Databases
	require.Len(t, dbs, 2)
	require.Equal(t, taskstore.DBConfig, dbs[0].Name)
	require.True(t, dbs[0].Backup.Exists)
	require.EqualValues(t, 5, dbs[0].Backup.SizeBytes)
	require.False(t, dbs[1].Backup.Exists, "the ops backup has not been written yet")

	for _, name := range []string{"ops", "config"} {
		rc.req = httptest.NewRequest(http.MethodPost, "/api/v1/databases/check?db="+name, nil)
		res, apiErr := handleDatabaseCheck(context.Background(), rc)
		require.Nil(t, apiErr)
		require.Empty(t, res.(*databaseActionResponse).Problems)

		rc.req = httptest.NewRequest(http.MethodPost, "/api/v1/databases/compact?db="+name, nil)
		_, apiErr = handleDatabaseCompact(context.Background(), rc)
		require.Nil(t, apiErr)
	}

	rc.req = httptest.NewRequest(http.MethodPost, "/api/v1/databases/compact?db=repo", nil)
	_, apiErr = handleDatabaseCompact(context.Background(), rc)
	require.NotNil(t, apiErr, "only the two known databases can be named")
}
