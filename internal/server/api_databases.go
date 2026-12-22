package server

import (
	"context"
	"time"

	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
)

type databaseEntry struct {
	taskstore.DBInfo
	Backup taskstore.BackupFileInfo `json:"backup"`
	// RetentionDays is how long finished tasks are kept before being removed (0 = forever); ops database only.
	RetentionDays int `json:"retentionDays,omitempty"`
}

type databasesResponse struct {
	Databases []databaseEntry `json:"databases"`
}

type databaseActionResponse struct {
	// Problems lists what a check found; empty means the database is sound.
	Problems    []string `json:"problems,omitempty"`
	BeforeBytes int64    `json:"beforeBytes,omitempty"`
	AfterBytes  int64    `json:"afterBytes,omitempty"`
}

func databaseServer(rc requestContext) (*Server, *apiError) {
	if srv, ok := rc.srv.(*Server); ok && srv.options.TaskHistory != nil {
		return srv, nil
	}

	return nil, requestError(serverapi.ErrorNotConnected, "there is no local database")
}

func databaseName(rc requestContext) (string, *apiError) {
	switch name := rc.queryParam("db"); name {
	case taskstore.DBConfig, taskstore.DBOps:
		return name, nil
	default:
		return "", requestError(serverapi.ErrorMalformedRequest, "db must be config or ops")
	}
}

// handleDatabasesList describes the server's two SQLite databases: where they are, their size, what is in
// them and their backup copies.
func handleDatabasesList(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := databaseServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	infos, err := srv.options.TaskHistory.DatabaseInfo()
	if err != nil {
		return nil, internalServerError(err)
	}

	out := databasesResponse{Databases: []databaseEntry{}}

	for _, info := range infos {
		e := databaseEntry{DBInfo: info}

		switch info.Name {
		case taskstore.DBConfig:
			e.Backup = taskstore.StatBackup(srv.options.ConfigBackupFile)
		case taskstore.DBOps:
			e.Backup = taskstore.StatBackup(srv.options.TaskHistoryBackupFile)
			e.RetentionDays = int(srv.options.TaskHistoryRetention / (24 * time.Hour))
		}

		out.Databases = append(out.Databases, e)
	}

	return out, nil
}

// handleDatabaseCompact reclaims a database's free space.
func handleDatabaseCompact(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := databaseServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	name, apiErr := databaseName(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	before, after, err := srv.options.TaskHistory.Compact(name)
	if err != nil {
		return nil, internalServerError(err)
	}

	return &databaseActionResponse{BeforeBytes: before, AfterBytes: after}, nil
}

// handleDatabaseCheck verifies a database's integrity.
func handleDatabaseCheck(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := databaseServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	name, apiErr := databaseName(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	problems, err := srv.options.TaskHistory.CheckIntegrity(name)
	if err != nil {
		return nil, internalServerError(err)
	}

	return &databaseActionResponse{Problems: problems}, nil
}
