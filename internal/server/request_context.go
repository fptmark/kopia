package server

import (
	"context"
	"net/http"
	"time"

	"github.com/gorilla/mux"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/mount"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/object"
	"github.com/kopia/kopia/snapshot"
)

//nolint:interfacebloat
type serverInterface interface {
	deleteSourceManager(ctx context.Context, id string, src snapshot.SourceInfo) bool
	generateShortTermAuthCookie(username string, now time.Time) (string, error)
	isAuthCookieValid(username, cookieValue string) bool
	getAuthorizer() auth.Authorizer
	getAuthenticator() auth.Authenticator
	getOptions() *Options
	snapshotAllSourceManagers(id string) map[snapshot.SourceInfo]*sourceManager
	taskManager() *uitask.Manager
	Refresh()
	getMountController(ctx context.Context, id string, rep repo.Repository, oid object.ID, createIfNotFound bool) (mount.Controller, error)
	deleteMount(id string, oid object.ID)
	listMounts(id string) map[object.ID]mount.Controller
	disconnect(ctx context.Context, id string) error
	requestShutdown(ctx context.Context)
	getOrCreateSourceManager(ctx context.Context, id string, src snapshot.SourceInfo) *sourceManager
	getInitRepositoryTaskID(id string) string
	getConnectOptions(cliOpts repo.ClientOptions) *repo.ConnectOptions
	ConnectRepo(ctx context.Context, id string, rep repo.Repository) error
	InitRepositoryAsync(ctx context.Context, id string, mode string, initializer InitRepositoryFunc, wait, retriesIndefinitely bool) (string, error)
	rootContext() context.Context
	// nextTaskTime returns repo+source+typ's next-execution time from taskScheduler's own queue -- see
	// taskScheduler.NextTaskTime's doc comment.
	nextTaskTime(repo, source string, typ TaskType) (time.Time, bool)
}

type requestContext struct {
	w    http.ResponseWriter
	req  *http.Request
	body []byte
	rep  repo.Repository
	srv  serverInterface

	// repoID is the connected-repo id this request resolved to: whatever {repoID} the matched route
	// supplied, or LegacyRepoID when the route carries none (every route does, until a later step
	// registers the /api/v1/repos/{repoID}/... alias -- see captureRequestContext).
	repoID string
}

func (r *requestContext) muxVar(s string) string {
	return mux.Vars(r.req)[s]
}

func (r *requestContext) queryParam(s string) string {
	return r.req.URL.Query().Get(s)
}
