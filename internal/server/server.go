// Package server implements Kopia API server handlers.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/exclusion"
	"github.com/kopia/kopia/internal/ignoreerr"
	"github.com/kopia/kopia/internal/mount"
	"github.com/kopia/kopia/internal/notifyhub"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/scheduler"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/notification"
	"github.com/kopia/kopia/notification/notifydata"
	"github.com/kopia/kopia/notification/notifytemplate"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/logging"
	"github.com/kopia/kopia/repo/maintenance"
	"github.com/kopia/kopia/repo/object"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
	"github.com/kopia/kopia/snapshot/snapshotmaintenance"
)

var userLog = logging.Module("kopia/server")

const (
	// retry initialization of repository starting at 1s doubling delay each time up to max 5 minutes
	// (1s, 2s, 4s, 8s, 16s, 32s, 64s, 128s, 256s, 300s, which then stays at 300s...)
	retryInitRepositorySleepOnError    = 1 * time.Second
	maxRetryInitRepositorySleepOnError = 5 * time.Minute

	kopiaAuthCookie         = "Kopia-Auth"
	kopiaAuthCookieTTL      = 1 * time.Minute
	kopiaAuthCookieAudience = "kopia"
	kopiaAuthCookieIssuer   = "kopia-server"
)

type csrfTokenOption int

const (
	csrfTokenRequired csrfTokenOption = 1 + iota
	csrfTokenNotRequired
)

type apiRequestFunc func(ctx context.Context, rc requestContext) (any, *apiError)

// Server exposes simple HTTP API for programmatically accessing Kopia features.
type Server struct {
	//nolint:containedctx
	rootctx context.Context // +checklocksignore

	OnShutdown    func(ctx context.Context) error
	options       Options
	authenticator auth.Authenticator
	authorizer    auth.Authorizer

	initTaskMutex sync.Mutex
	// +checklocks:initTaskMutex
	// initRepositoryTaskID is keyed by repo id; a non-empty entry means that repo is currently being
	// opened. Per-id so two concurrent InitRepositoryAsync calls for two different ids don't clobber or
	// clear each other's task id (see InitRepositoryAsync/getInitRepositoryTaskID).
	initRepositoryTaskID map[string]string

	serverMutex sync.RWMutex

	parallelSnapshotsMutex sync.Mutex

	// +checklocks:parallelSnapshotsMutex
	parallelSnapshotsChanged *sync.Cond // condition triggered on change to currentParallelSnapshots or maxParallelSnapshots

	// +checklocks:parallelSnapshotsMutex
	currentParallelSnapshots int
	// +checklocks:parallelSnapshotsMutex
	maxParallelSnapshots int

	// +checklocks:parallelSnapshotsMutex
	pendingMultiSnapshotStatus notifydata.MultiSnapshotStatus

	// verify holds one *verifier per connected repo id, keyed the same way s.repos is. It is its own
	// verifierRegistry (a dedicated RWMutex, never serverMutex) rather than a field on connectedRepo,
	// because currentVerifier is called from deep inside code that already holds serverMutex as a writer
	// (e.g. syncSourcesLocked via sourceManager scheduling) -- an RLock against serverMutex there would
	// deadlock against serverMutex's own non-reentrant Lock, which a plain field on the s.repos map would
	// require. verifierRegistry's own mutex has no such caller, so get/set/delete are always safe. Writes
	// still happen only inside setRepositoryLocked, under serverMutex's write lock, same as before.
	verify verifierRegistry

	// wakeMu guards wakeGraceUntil, the one shared "did we just resume from a gap in wall-clock continuity"
	// signal (see watchForSleep/justWokeFromSleep) -- replaces what used to be the health check's own
	// private copy of this detection, so a scheduled snapshot that fails right after the same gap is covered
	// too, not just whatever the health check's own next tick notices.
	wakeMu         sync.Mutex
	wakeLastTick   time.Time // +checklocks:wakeMu
	wakeGraceUntil time.Time // +checklocks:wakeMu

	// notifier receives events for the notification destinations; notifyHub is the real one (nil in tests).
	notifier  eventSink
	notifyHub *notifyhub.Hub
	// ignored holds the rules for errors that are not reported (nil when there is no preferences file).
	ignored *ignoreerr.Store
	// exclusions holds the exclusion rules (nil when there is no preferences file).
	exclusions *exclusion.Store

	taskmgr              *uitask.Manager
	authCookieSigningKey []byte

	// channel to which we can post to trigger scheduler re-evaluation.
	schedulerRefresh chan string

	// +checklocks:serverMutex
	sched *scheduler.Scheduler

	nextRefreshTimeLock sync.Mutex

	// +checklocks:nextRefreshTimeLock
	nextRefreshTime time.Time

	// repos holds every connected repository, keyed by repo ID. This is now the sole owner of rep,
	// sourceManagers, mounts, maint and snapVerifs -- the real collision-risk state the multi-repo
	// investigation flagged (SourceInfo/object.ID have no repo discriminator of their own). verify stays in
	// its own per-id registry instead -- see Server.verify's doc comment for the deadlock risk that keeps it
	// out of this map. See multi-repo-implementation-plan.md.
	// +checklocks:serverMutex
	repos map[string]*connectedRepo

	grpcServerState
}

// connectedRepo holds the state specific to one connected repository. sourceManagers, mounts and
// snapVerifs are nested here (rather than keyed server-wide by a new composite {repo, SourceInfo}/
// {repo, object.ID} type) so that two different repos producing the same SourceInfo or object.ID can never
// collide, and so a per-repo teardown is just dropping the whole struct. maint lives here too -- every
// access already goes through serverMutex, so nothing stops it being per-repo like
// rep/sourceManagers/mounts/snapVerifs. verify is the one exception, kept per-id in its own verifierRegistry
// instead (see Server.verify's doc comment): unlike snapVerifs, currentVerifier is sometimes called from
// code that already holds serverMutex as a writer, where an RLock to resolve this map would deadlock.
type connectedRepo struct {
	id    string
	rep   repo.Repository
	maint *srvMaintenance

	sourceManagers map[snapshot.SourceInfo]*sourceManager
	mounts         map[object.ID]mount.Controller

	// snapVerifs tracks the read-back verifications of single snapshots that are queued or running against
	// this repo's storage. Per-repo because "one at a time" is a same-storage constraint (see
	// snapshot_verify_run.go's own comment on snapVerifyRegistry): two different repos' verifies don't
	// compete for the same storage and have no reason to serialize against each other. See
	// scheduler-design.md §10.
	snapVerifs snapVerifyRegistry
}

// snapVerifsFor returns id's snapVerifyRegistry, resolved under serverMutex the same way
// getOrCreateSourceManager/deleteSourceManager resolve their connectedRepo. If id isn't currently
// connected -- the repo disconnected while a verify against it was still in flight, a rare race rather than
// a case worth plumbing an error through every caller for -- it returns a fresh registry that nothing else
// holds a reference to, so add/turn/update on it are harmless no-ops that simply get garbage collected.
func (s *Server) snapVerifsFor(id string) *snapVerifyRegistry {
	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	if cr := s.repos[id]; cr != nil {
		return &cr.snapVerifs
	}

	return &snapVerifyRegistry{}
}

// verifierRegistry is a small id-keyed map with its own mutex (never serverMutex -- see Server.verify's
// doc comment), so a *verifier can be looked up for a specific repo id without the clobbering that a single
// shared slot had, and without the deadlock risk that storing it inside the serverMutex-guarded s.repos map
// would have.
type verifierRegistry struct {
	mu sync.RWMutex
	m  map[string]*verifier
}

func (r *verifierRegistry) get(id string) *verifier {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.m[id]
}

func (r *verifierRegistry) set(id string, v *verifier) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.m == nil {
		r.m = map[string]*verifier{}
	}

	r.m[id] = v
}

// delete removes and returns id's verifier, or nil if it had none.
func (r *verifierRegistry) delete(id string) *verifier {
	r.mu.Lock()
	defer r.mu.Unlock()

	v := r.m[id]
	delete(r.m, id)

	return v
}

// LegacyRepoID is the fixed ID every repo connects under today, since nothing yet lets more than one repo
// be connected at once (the entire HTTP/gRPC routing layer, and anything else not yet threaded through
// connectedRepo, resolves through this one well-known ID). Stops being needed once Stage 2 threads a real
// repo ID through HTTP requests. // TODO(stage-2): remove once request routing carries its own repo ID.
const LegacyRepoID = "default"

// legacyRepo returns the one repo connected under LegacyRepoID, or nil if none is connected.
// +checklocksread:s.serverMutex
func (s *Server) legacyRepo() *connectedRepo {
	return s.repos[LegacyRepoID]
}

// registerAPI registers h at path for methods, and again at the same path nested under
// /api/v1/repos/{repoID}/... -- the alias Stage 4/5 will use once a persisted registry and GUI exist.
// captureRequestContext resolves {repoID} when present and falls back to LegacyRepoID when it isn't, so
// this registration's own behavior at path is byte-for-byte unchanged.
func registerAPI(m *mux.Router, path string, h http.HandlerFunc, methods ...string) {
	m.HandleFunc(path, h).Methods(methods...)
	m.HandleFunc("/api/v1/repos/{repoID}"+strings.TrimPrefix(path, "/api/v1"), h).Methods(methods...)
}

// SetupHTMLUIAPIHandlers registers API requests required by the HTMLUI.
func (s *Server) SetupHTMLUIAPIHandlers(m *mux.Router) {
	// sources
	registerAPI(m, "/api/v1/sources", s.handleUI(handleSourcesList), http.MethodGet)
	registerAPI(m, "/api/v1/sources", s.handleUI(handleSourcesCreate), http.MethodPost)
	registerAPI(m, "/api/v1/sources/upload", s.handleUI(handleUpload), http.MethodPost)
	registerAPI(m, "/api/v1/sources/cancel", s.handleUI(handleCancel), http.MethodPost)
	registerAPI(m, "/api/v1/sources/verifications", s.handleUI(handleSourceVerifications), http.MethodPost)

	// snapshots
	registerAPI(m, "/api/v1/snapshots", s.handleUI(handleListSnapshots), http.MethodGet)
	registerAPI(m, "/api/v1/snapshots/storage-stats", s.handleUI(handleSnapshotStorageStats), http.MethodGet)
	registerAPI(m, "/api/v1/snapshots/task", s.handleUI(handleSnapshotTask), http.MethodGet)
	registerAPI(m, "/api/v1/snapshots/diff", s.handleUI(handleSnapshotDiff), http.MethodGet)
	registerAPI(m, "/api/v1/snapshots/verify", s.handleUI(handleSnapshotsVerify), http.MethodPost)
	registerAPI(m, "/api/v1/snapshots/verifications", s.handleUI(handleSnapshotVerifications), http.MethodPost)
	registerAPI(m, "/api/v1/snapshots/verifications/{id}/failures", s.handleUI(handleVerificationFailures), http.MethodGet)
	registerAPI(m, "/api/v1/snapshots/delete", s.handleUI(handleDeleteSnapshots), http.MethodPost)
	registerAPI(m, "/api/v1/snapshots/edit", s.handleUI(handleEditSnapshots), http.MethodPost)
	registerAPI(m, "/api/v1/policy", s.handleUI(handlePolicyGet), http.MethodGet)
	registerAPI(m, "/api/v1/policy", s.handleUI(handlePolicyPut), http.MethodPut)
	registerAPI(m, "/api/v1/policy", s.handleUI(handlePolicyDelete), http.MethodDelete)
	registerAPI(m, "/api/v1/policy/resolve", s.handleUI(handlePolicyResolve), http.MethodPost)
	registerAPI(m, "/api/v1/policies", s.handleUI(handlePolicyList), http.MethodGet)
	registerAPI(m, "/api/v1/refresh", s.handleUI(handleRefresh), http.MethodPost)
	registerAPI(m, "/api/v1/objects/{objectID}", s.requireAuth(csrfTokenNotRequired, handleObjectGet), http.MethodGet)
	registerAPI(m, "/api/v1/restore", s.handleUI(handleRestore), http.MethodPost)
	registerAPI(m, "/api/v1/estimate", s.handleUI(handleEstimate), http.MethodPost)
	registerAPI(m, "/api/v1/paths/resolve", s.handleUI(handlePathResolve), http.MethodPost)
	registerAPI(m, "/api/v1/cli", s.handleUI(handleCLIInfo), http.MethodGet)
	registerAPI(m, "/api/v1/repo/status", s.handleUIPossiblyNotConnected(handleRepoStatus), http.MethodGet)
	registerAPI(m, "/api/v1/repo/storage-usage", s.handleUI(handleRepoStorageUsage), http.MethodGet)
	registerAPI(m, "/api/v1/repo/content-stats", s.handleUI(handleRepoContentStats), http.MethodGet)
	registerAPI(m, "/api/v1/repo/pending-delete", s.handleUI(handleRepoPendingDelete), http.MethodGet)
	registerAPI(m, "/api/v1/verify/status", s.handleUIPossiblyNotConnected(handleVerifyStatus), http.MethodGet)
	registerAPI(m, "/api/v1/verify/run", s.handleUI(handleVerifyRun), http.MethodPost)
	registerAPI(m, "/api/v1/verify/failing/dismiss", s.handleUI(handleVerifyDismiss), http.MethodPost)
	registerAPI(m, "/api/v1/verify/checks/dismiss", s.handleUI(handleVerifyChecksDismiss), http.MethodPost)
	registerAPI(m, "/api/v1/verify/test-notification", s.handleUI(handleVerifyTestNotification), http.MethodPost)
	registerAPI(m, "/api/v1/exclusions", s.handleUI(handleExclusionsList), http.MethodGet)
	registerAPI(m, "/api/v1/exclusions", s.handleUI(handleExclusionsAdd), http.MethodPost)
	registerAPI(m, "/api/v1/exclusions/net", s.handleUI(handleExclusionsNet), http.MethodGet)
	registerAPI(m, "/api/v1/exclusions/reconcile", s.handleUI(handleExclusionsReconcile), http.MethodPost)
	registerAPI(m, "/api/v1/exclusions/covered", s.handleUI(handleExclusionsCovered), http.MethodPost)
	registerAPI(m, "/api/v1/exclusions/preview", s.handleUI(handleExclusionsPreview), http.MethodPost)
	registerAPI(m, "/api/v1/exclusions/{id}", s.handleUI(handleExclusionsRemove), http.MethodDelete)
	registerAPI(m, "/api/v1/exclusions/{id}", s.handleUI(handleExclusionsEdit), http.MethodPut)
	registerAPI(m, "/api/v1/ignored-errors", s.handleUIPossiblyNotConnected(handleIgnoredErrorsList), http.MethodGet)
	registerAPI(m, "/api/v1/ignored-errors", s.handleUIPossiblyNotConnected(handleIgnoredErrorsAdd), http.MethodPost)
	registerAPI(m, "/api/v1/ignored-errors/{id}", s.handleUIPossiblyNotConnected(handleIgnoredErrorsRemove), http.MethodDelete)
	registerAPI(m, "/api/v1/ignored-errors/{id}", s.handleUIPossiblyNotConnected(handleIgnoredErrorsEdit), http.MethodPut)
	registerAPI(m, "/api/v1/rules/status", s.handleUI(handleRulesStatus), http.MethodPost)
	registerAPI(m, "/api/v1/rules/overlap", s.handleUI(handleRulesOverlap), http.MethodPost)
	registerAPI(m, "/api/v1/notifications/destinations", s.handleUIPossiblyNotConnected(handleNotificationDestinationsGet), http.MethodGet)
	registerAPI(m, "/api/v1/notifications/destinations", s.handleUIPossiblyNotConnected(handleNotificationDestinationsPut), http.MethodPut)
	registerAPI(m, "/api/v1/notifications/destinations/{id}/test", s.handleUIPossiblyNotConnected(handleNotificationDestinationTest), http.MethodPost)
	registerAPI(m, "/api/v1/notifications/smtp-test", s.handleUIPossiblyNotConnected(handleNotificationSMTPTest), http.MethodPost)
	registerAPI(m, "/api/v1/notifications/preview", s.handleUIPossiblyNotConnected(handleNotificationPreview), http.MethodGet)
	registerAPI(m, "/api/v1/notifications/log", s.handleUIPossiblyNotConnected(handleNotificationLog), http.MethodGet)
	registerAPI(m, "/api/v1/search-range", s.handleUI(handleSearchRange), http.MethodGet)
	registerAPI(m, "/api/v1/search", s.handleUI(handleSearchStart), http.MethodPost)
	registerAPI(m, "/api/v1/search/{id}", s.handleUI(handleSearchStatus), http.MethodGet)
	registerAPI(m, "/api/v1/search/{id}", s.handleUI(handleSearchCancel), http.MethodDelete)
	registerAPI(m, "/api/v1/repo/sync", s.handleUI(handleRepoSync), http.MethodPost)
	registerAPI(m, "/api/v1/repo/connect", s.handleUIPossiblyNotConnected(handleRepoConnect), http.MethodPost)
	registerAPI(m, "/api/v1/repo/exists", s.handleUIPossiblyNotConnected(handleRepoExists), http.MethodPost)
	registerAPI(m, "/api/v1/repo/create", s.handleUIPossiblyNotConnected(handleRepoCreate), http.MethodPost)
	registerAPI(m, "/api/v1/repo/description", s.handleUI(handleRepoSetDescription), http.MethodPost)
	registerAPI(m, "/api/v1/repo/disconnect", s.handleUI(handleRepoDisconnect), http.MethodPost)
	registerAPI(m, "/api/v1/repo/algorithms", s.handleUIPossiblyNotConnected(handleRepoSupportedAlgorithms), http.MethodGet)
	registerAPI(m, "/api/v1/repo/throttle", s.handleUI(handleRepoGetThrottle), http.MethodGet)
	registerAPI(m, "/api/v1/repo/throttle", s.handleUI(handleRepoSetThrottle), http.MethodPut)

	registerAPI(m, "/api/v1/mounts", s.handleUI(handleMountCreate), http.MethodPost)
	registerAPI(m, "/api/v1/mounts/{rootObjectID}", s.handleUI(handleMountDelete), http.MethodDelete)
	registerAPI(m, "/api/v1/mounts/{rootObjectID}", s.handleUI(handleMountGet), http.MethodGet)
	registerAPI(m, "/api/v1/mounts", s.handleUI(handleMountList), http.MethodGet)

	registerAPI(m, "/api/v1/current-user", s.handleUIPossiblyNotConnected(handleCurrentUser), http.MethodGet)
	registerAPI(m, "/api/v1/ui-preferences", s.handleUIPossiblyNotConnected(handleGetUIPreferences), http.MethodGet)
	registerAPI(m, "/api/v1/ui-preferences", s.handleUIPossiblyNotConnected(handleSetUIPreferences), http.MethodPut)

	registerAPI(m, "/api/v1/tasks-summary", s.handleUIPossiblyNotConnected(handleTaskSummary), http.MethodGet)
	registerAPI(m, "/api/v1/tasks", s.handleUIPossiblyNotConnected(handleTaskList), http.MethodGet)
	registerAPI(m, "/api/v1/tasks/upcoming", s.handleUI(handleTasksUpcoming), http.MethodGet)
	registerAPI(m, "/api/v1/tasks/{taskID}", s.handleUIPossiblyNotConnected(handleTaskInfo), http.MethodGet)
	registerAPI(m, "/api/v1/tasks/{taskID}/errors", s.handleUIPossiblyNotConnected(handleTaskErrors), http.MethodGet)
	registerAPI(m, "/api/v1/repo/storage-usage-history", s.handleUI(handleStorageUsageHistory), http.MethodGet)
	registerAPI(m, "/api/v1/tasks/{taskID}/logs", s.handleUIPossiblyNotConnected(handleTaskLogs), http.MethodGet)
	registerAPI(m, "/api/v1/tasks/{taskID}/cancel", s.handleUIPossiblyNotConnected(handleTaskCancel), http.MethodPost)

	registerAPI(m, "/api/v1/notificationProfiles", s.handleUI(handleNotificationProfileCreate), http.MethodPost)
	registerAPI(m, "/api/v1/notificationProfiles/{profileName}", s.handleUI(handleNotificationProfileDelete), http.MethodDelete)
	registerAPI(m, "/api/v1/notificationProfiles/{profileName}", s.handleUI(handleNotificationProfileGet), http.MethodGet)
	registerAPI(m, "/api/v1/notificationProfiles", s.handleUI(handleNotificationProfileList), http.MethodGet)

	registerAPI(m, "/api/v1/testNotificationProfile", s.handleUI(handleNotificationProfileTest), http.MethodPost)
}

// SetupControlAPIHandlers registers control API handlers.
func (s *Server) SetupControlAPIHandlers(m *mux.Router) {
	// server control API, requires authentication as `server-control` and no CSRF token.
	registerAPI(m, "/api/v1/control/sources", s.handleServerControlAPI(handleSourcesList), http.MethodGet)
	registerAPI(m, "/api/v1/control/status", s.handleServerControlAPIPossiblyNotConnected(handleRepoStatus), http.MethodGet)
	registerAPI(m, "/api/v1/control/flush", s.handleServerControlAPI(handleFlush), http.MethodPost)
	registerAPI(m, "/api/v1/control/refresh", s.handleServerControlAPI(handleRefresh), http.MethodPost)
	registerAPI(m, "/api/v1/control/shutdown", s.handleServerControlAPIPossiblyNotConnected(handleShutdown), http.MethodPost)
	registerAPI(m, "/api/v1/control/trigger-snapshot", s.handleServerControlAPI(handleUpload), http.MethodPost)
	registerAPI(m, "/api/v1/control/cancel-snapshot", s.handleServerControlAPI(handleCancel), http.MethodPost)
	registerAPI(m, "/api/v1/control/pause-source", s.handleServerControlAPI(handlePause), http.MethodPost)
	registerAPI(m, "/api/v1/control/resume-source", s.handleServerControlAPI(handleResume), http.MethodPost)
	registerAPI(m, "/api/v1/control/throttle", s.handleServerControlAPI(handleRepoGetThrottle), http.MethodGet)
	registerAPI(m, "/api/v1/control/throttle", s.handleServerControlAPI(handleRepoSetThrottle), http.MethodPut)
}

func (s *Server) rootContext() context.Context {
	return s.rootctx
}

func (s *Server) isAuthenticated(rc requestContext) bool {
	authn := rc.srv.getAuthenticator()
	if authn == nil {
		return true
	}

	username, password, ok := rc.req.BasicAuth()
	if !ok {
		rc.w.Header().Set("WWW-Authenticate", `Basic realm="Kopia"`)
		http.Error(rc.w, "Missing credentials.\n", http.StatusUnauthorized)

		return false
	}

	if c, err := rc.req.Cookie(kopiaAuthCookie); err == nil && c != nil {
		if rc.srv.isAuthCookieValid(username, c.Value) {
			// found a short-term JWT cookie that matches given username, trust it.
			// this avoids potentially expensive password hashing inside the authenticator.
			return true
		}
	}

	if !authn.IsValid(rc.req.Context(), rc.rep, username, password) {
		rc.w.Header().Set("WWW-Authenticate", `Basic realm="Kopia"`)
		http.Error(rc.w, "Access denied.\n", http.StatusUnauthorized)

		// Log failed authentication attempt
		userLog(rc.req.Context()).Warnf("failed login attempt by client %s for user %s", rc.req.RemoteAddr, username)

		return false
	}

	now := clock.Now()

	ac, err := rc.srv.generateShortTermAuthCookie(username, now)
	if err != nil {
		userLog(rc.req.Context()).Errorf("unable to generate short-term auth cookie: %v", err)
	} else {
		http.SetCookie(rc.w, &http.Cookie{
			Name:    kopiaAuthCookie,
			Value:   ac,
			Expires: now.Add(kopiaAuthCookieTTL),
			Path:    "/",
		})

		if s.options.LogRequests {
			// Log successful authentication
			userLog(rc.req.Context()).Infof("successful login by client %s for user %s", rc.req.RemoteAddr, username)
		}
	}

	return true
}

func (s *Server) isAuthCookieValid(username, cookieValue string) bool {
	tok, err := jwt.ParseWithClaims(cookieValue, &jwt.RegisteredClaims{}, func(_ *jwt.Token) (any, error) {
		return s.authCookieSigningKey, nil
	})
	if err != nil {
		return false
	}

	sc, ok := tok.Claims.(*jwt.RegisteredClaims)
	if !ok {
		return false
	}

	return sc.Subject == username
}

func (s *Server) generateShortTermAuthCookie(username string, now time.Time) (string, error) {
	//nolint:wrapcheck
	return jwt.NewWithClaims(jwt.SigningMethodHS256, &jwt.RegisteredClaims{
		Subject:   username,
		NotBefore: jwt.NewNumericDate(now.Add(-time.Minute)),
		ExpiresAt: jwt.NewNumericDate(now.Add(kopiaAuthCookieTTL)),
		IssuedAt:  jwt.NewNumericDate(now),
		Audience:  jwt.ClaimStrings{kopiaAuthCookieAudience},
		ID:        uuid.New().String(),
		Issuer:    kopiaAuthCookieIssuer,
	}).SignedString(s.authCookieSigningKey)
}

func (s *Server) captureRequestContext(w http.ResponseWriter, r *http.Request) requestContext {
	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	id := mux.Vars(r)["repoID"]
	if id == "" {
		id = LegacyRepoID
	}

	var rep repo.Repository

	if cr := s.repos[id]; cr != nil {
		rep = cr.rep
	}

	return requestContext{
		w:      w,
		req:    r,
		rep:    rep,
		srv:    s,
		repoID: id,
	}
}

func (s *Server) getAuthenticator() auth.Authenticator {
	return s.authenticator
}

func (s *Server) getAuthorizer() auth.Authorizer {
	return s.authorizer
}

func (s *Server) getOptions() *Options {
	return &s.options
}

func (s *Server) taskManager() *uitask.Manager {
	return s.taskmgr
}

func (s *Server) requireAuth(checkCSRFToken csrfTokenOption, f func(ctx context.Context, rc requestContext)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rc := s.captureRequestContext(w, r)

		//nolint:contextcheck
		if !s.isAuthenticated(rc) {
			return
		}

		if checkCSRFToken == csrfTokenRequired {
			if !s.validateCSRFToken(r) {
				http.Error(w, "Invalid or missing CSRF token.\n", http.StatusUnauthorized)
				return
			}
		}

		f(r.Context(), rc)
	}
}

type isAuthorizedFunc func(ctx context.Context, rc requestContext) bool

func (s *Server) handleServerControlAPI(f apiRequestFunc) http.HandlerFunc {
	return s.handleServerControlAPIPossiblyNotConnected(func(ctx context.Context, rc requestContext) (any, *apiError) {
		if rc.rep == nil {
			return nil, requestError(serverapi.ErrorNotConnected, "not connected")
		}

		return f(ctx, rc)
	})
}

func (s *Server) handleServerControlAPIPossiblyNotConnected(f apiRequestFunc) http.HandlerFunc {
	return s.handleRequestPossiblyNotConnected(requireServerControlUser, csrfTokenNotRequired, func(ctx context.Context, rc requestContext) (any, *apiError) {
		return f(ctx, rc)
	})
}

func (s *Server) handleUI(f apiRequestFunc) http.HandlerFunc {
	return s.handleRequestPossiblyNotConnected(requireUIUser, csrfTokenRequired, func(ctx context.Context, rc requestContext) (any, *apiError) {
		if rc.rep == nil {
			return nil, requestError(serverapi.ErrorNotConnected, "not connected")
		}

		return f(ctx, rc)
	})
}

func (s *Server) handleUIPossiblyNotConnected(f apiRequestFunc) http.HandlerFunc {
	return s.handleRequestPossiblyNotConnected(requireUIUser, csrfTokenRequired, f)
}

func (s *Server) handleRequestPossiblyNotConnected(isAuthorized isAuthorizedFunc, checkCSRFToken csrfTokenOption, f apiRequestFunc) http.HandlerFunc {
	return s.requireAuth(checkCSRFToken, func(ctx context.Context, rc requestContext) {
		// we must pre-read request body before acquiring the lock as it sometimes leads to deadlock
		// in HTTP/2 server.
		// See https://github.com/golang/go/issues/40816
		body, berr := io.ReadAll(rc.req.Body)
		if berr != nil {
			http.Error(rc.w, "error reading request body", http.StatusInternalServerError)
			return
		}

		rc.body = body

		if s.options.LogRequests {
			userLog(ctx).Debugf("request %v (%v bytes)", rc.req.URL, len(body))
		}

		rc.w.Header().Set("Content-Type", "application/json")

		e := json.NewEncoder(rc.w)
		e.SetIndent("", "  ")

		var (
			v   any
			err *apiError
		)

		// process the request while ignoring the cancellation signal
		// to ensure all goroutines started by it won't be canceled
		// when the request finishes.
		ctx = context.WithoutCancel(ctx)

		if isAuthorized(ctx, rc) {
			v, err = f(ctx, rc)
		} else {
			err = accessDeniedError()
		}

		if err == nil {
			if b, ok := v.([]byte); ok {
				if _, err := rc.w.Write(b); err != nil {
					userLog(ctx).Errorf("error writing response: %v", err)
				}
			} else if err := e.Encode(v); err != nil {
				userLog(ctx).Errorf("error encoding response: %v", err)
			}

			return
		}

		rc.w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		rc.w.Header().Set("X-Content-Type-Options", "nosniff")
		rc.w.WriteHeader(err.httpErrorCode)

		if s.options.LogRequests && err.apiErrorCode == serverapi.ErrorNotConnected {
			userLog(ctx).Debugf("%v: error code %v message %v", rc.req.URL, err.apiErrorCode, err.message)
		}

		_ = e.Encode(&serverapi.ErrorResponse{
			Code:  err.apiErrorCode,
			Error: err.message,
		})
	})
}

func (s *Server) refreshAsync() {
	// prevent refresh from being runnable.
	s.nextRefreshTimeLock.Lock()
	s.nextRefreshTime = clock.Now().Add(s.options.RefreshInterval)
	s.nextRefreshTimeLock.Unlock()

	go s.Refresh()
}

// Refresh refreshes the state of the server in response to external signal (e.g. SIGHUP).
func (s *Server) Refresh() {
	s.serverMutex.Lock()
	defer s.serverMutex.Unlock()

	ctx := s.rootctx

	if err := s.refreshLocked(ctx); err != nil {
		userLog(s.rootctx).Warnw("refresh error", "err", err)
	}
}

// +checklocks:s.serverMutex
func (s *Server) refreshLocked(ctx context.Context) error {
	if len(s.repos) == 0 {
		return nil
	}

	s.nextRefreshTimeLock.Lock()
	s.nextRefreshTime = clock.Now().Add(s.options.RefreshInterval)
	s.nextRefreshTimeLock.Unlock()

	for _, cr := range s.repos {
		if err := cr.rep.Refresh(ctx); err != nil {
			return errors.Wrap(err, "unable to refresh repository")
		}

		if err := s.syncSourcesLocked(ctx, cr); err != nil {
			return errors.Wrap(err, "unable to sync sources")
		}

		if cr.maint != nil {
			cr.maint.refresh(ctx, false)
		}
	}

	if s.authenticator != nil {
		if err := s.authenticator.Refresh(ctx); err != nil {
			userLog(ctx).Errorf("unable to refresh authenticator: %v", err)
		}
	}

	if s.authorizer != nil {
		if err := s.authorizer.Refresh(ctx); err != nil {
			userLog(ctx).Errorf("unable to refresh authorizer: %v", err)
		}
	}

	return nil
}

func handleRefresh(ctx context.Context, rc requestContext) (any, *apiError) {
	// refresh is an alias for /repo/sync
	return handleRepoSync(ctx, rc)
}

func handleFlush(ctx context.Context, rc requestContext) (any, *apiError) {
	rw, ok := rc.rep.(repo.RepositoryWriter)
	if !ok {
		return nil, repositoryNotWritableError()
	}

	if err := rw.Flush(ctx); err != nil {
		return nil, internalServerError(err)
	}

	return &serverapi.Empty{}, nil
}

func handleShutdown(ctx context.Context, rc requestContext) (any, *apiError) {
	userLog(ctx).Info("shutting down due to API request")

	rc.srv.requestShutdown(ctx)

	return &serverapi.Empty{}, nil
}

func (s *Server) requestShutdown(ctx context.Context) {
	if f := s.OnShutdown; f != nil {
		go func() {
			if err := f(ctx); err != nil {
				userLog(ctx).Errorf("shutdown failed: %v", err)
			}
		}()
	}
}

func (s *Server) setMaxParallelSnapshotsLocked(maxParallel int) {
	s.parallelSnapshotsMutex.Lock()
	defer s.parallelSnapshotsMutex.Unlock()

	s.maxParallelSnapshots = maxParallel
	s.parallelSnapshotsChanged.Broadcast()
}

func (s *Server) beginUpload(ctx context.Context, src snapshot.SourceInfo) bool {
	s.parallelSnapshotsMutex.Lock()
	defer s.parallelSnapshotsMutex.Unlock()

	for s.currentParallelSnapshots >= s.maxParallelSnapshots && ctx.Err() == nil {
		userLog(ctx).Debugf("waiting on for parallel snapshot upload slot to be available %v", src)
		s.parallelSnapshotsChanged.Wait()
	}

	if ctx.Err() != nil {
		// context closed
		return false
	}

	// at this point s.currentParallelSnapshots < s.maxParallelSnapshots and we are locked
	s.currentParallelSnapshots++

	return true
}

func (s *Server) endUpload(ctx context.Context, src snapshot.SourceInfo, mwe *notifydata.ManifestWithError) {
	s.parallelSnapshotsMutex.Lock()
	defer s.parallelSnapshotsMutex.Unlock()

	userLog(ctx).Debugf("finished uploading %v", src)

	mwe = withoutIgnoredFailures(s.ignored, src.Path, mwe)

	s.currentParallelSnapshots--

	s.pendingMultiSnapshotStatus.Snapshots = append(s.pendingMultiSnapshotStatus.Snapshots, mwe)

	// send a single snapshot report when last parallel snapshot completes.
	if s.currentParallelSnapshots == 0 {
		go s.sendSnapshotReport(s.pendingMultiSnapshotStatus)

		s.pendingMultiSnapshotStatus.Snapshots = nil
	}

	// notify one of the waiters
	s.parallelSnapshotsChanged.Signal()
}

func (s *Server) sendSnapshotReport(st notifydata.MultiSnapshotStatus) {
	s.serverMutex.Lock()

	var rep repo.Repository

	if cr := s.legacyRepo(); cr != nil {
		rep = cr.rep
	}

	s.serverMutex.Unlock()

	// send the notification without blocking if we still have the repository
	// it's possible that repository was closed in the meantime.
	if rep != nil {
		notification.Send(s.rootctx, rep, "snapshot-report", st, s.reportSeverity(st), s.notificationTemplateOptions())
	}
}

func (*Server) reportSeverity(st notifydata.MultiSnapshotStatus) notification.Severity {
	// TODO - this is a duplicate of the code in command_snapshot_create.go - we should unify this.
	switch st.OverallStatusCode() {
	case notifydata.StatusCodeFatal:
		return notification.SeverityError
	case notifydata.StatusCodeWarnings:
		return notification.SeverityWarning
	default:
		return notification.SeverityReport
	}
}

func (s *Server) enableErrorNotifications() bool {
	return s.options.EnableErrorNotifications
}

func (s *Server) notificationTemplateOptions() notifytemplate.Options {
	return s.options.NotifyTemplateOptions
}

// ConnectRepo connects rep under id, replacing (tearing down first) whatever was previously connected
// under that id, if anything.
func (s *Server) ConnectRepo(ctx context.Context, id string, rep repo.Repository) error {
	if rep == nil {
		return errors.New("rep must not be nil; use DisconnectRepo to disconnect")
	}

	s.serverMutex.Lock()
	defer s.serverMutex.Unlock()

	return s.setRepositoryLocked(ctx, id, rep)
}

// DisconnectRepo disconnects whatever is connected under id, if anything.
func (s *Server) DisconnectRepo(ctx context.Context, id string) error {
	s.serverMutex.Lock()
	defer s.serverMutex.Unlock()

	return s.setRepositoryLocked(ctx, id, nil)
}

// setRepositoryLocked is ConnectRepo/DisconnectRepo's shared core (rep nil means disconnect). s.repos[id]
// is the sole owner of this repo's rep/sourceManagers/mounts; maint/verify are still Server-scoped
// singular fields (see their doc comments), so this function still only supports one id actually being
// connected at a time -- replacing id A while id B is connected would incorrectly tear down B's
// maint/verify. True multi-repo maint/verify is a later stage's problem; every caller today only ever
// uses LegacyRepoID, so this invariant always holds in practice.
// +checklocks:s.serverMutex
func (s *Server) setRepositoryLocked(ctx context.Context, id string, rep repo.Repository) error {
	existing := s.repos[id]

	if existing != nil && existing.rep == rep {
		// nothing to do
		return nil
	}

	if existing != nil {
		s.unmountAllLocked(ctx, existing)

		// close previous source managers
		userLog(ctx).Debug("stopping all source managers")
		s.stopAllSourceManagersLocked(ctx, existing)
		userLog(ctx).Debug("stopped all source managers")

		if err := existing.rep.Close(ctx); err != nil {
			return errors.Wrap(err, "unable to close previous repository")
		}

		// stop maintenance manager
		if existing.maint != nil {
			existing.maint.stop(ctx)
		}

		if v := s.verify.delete(id); v != nil {
			v.stop()
		}

		delete(s.repos, id)
	}

	if rep == nil {
		return nil
	}

	cr := &connectedRepo{
		id:             id,
		rep:            rep,
		sourceManagers: map[snapshot.SourceInfo]*sourceManager{},
		mounts:         map[object.ID]mount.Controller{},
	}
	// cr must already be reachable via s.repos[id] before syncSourcesLocked runs, since it calls isLocal
	// partway through, which needs cr.
	s.repos[id] = cr

	if err := s.syncSourcesLocked(ctx, cr); err != nil {
		s.stopAllSourceManagersLocked(ctx, cr)
		delete(s.repos, id)

		return err
	}

	cr.maint = maybeStartMaintenanceManager(ctx, id, rep, s, s.options.MinMaintenanceInterval)

	if s.options.EnableVerifier {
		s.verify.set(id, startVerifier(ctx, s, id, rep))
	}

	// the scheduler itself is started once in New() and stopped only in Close() -- it runs for the whole
	// process lifetime now, not 1:1 with a single repo's connection. Nudge it to pick up this repo's items
	// right away instead of waiting out whatever it's currently sleeping until.
	s.refreshScheduler("repository connected")

	return nil
}

// +checklocks:s.serverMutex
func (s *Server) stopAllSourceManagersLocked(ctx context.Context, cr *connectedRepo) {
	for _, sm := range cr.sourceManagers {
		sm.stop(ctx)
	}

	for _, sm := range cr.sourceManagers {
		sm.waitUntilStopped()
	}

	cr.sourceManagers = map[snapshot.SourceInfo]*sourceManager{}
}

// +checklocks:s.serverMutex
func (s *Server) syncSourcesLocked(ctx context.Context, cr *connectedRepo) error {
	sources := map[snapshot.SourceInfo]bool{}

	snapshotSources, err := snapshot.ListSources(ctx, cr.rep)
	if err != nil {
		return errors.Wrap(err, "unable to list sources")
	}

	policies, err := policy.ListPolicies(ctx, cr.rep)
	if err != nil {
		return errors.Wrap(err, "unable to list sources")
	}

	// user@host policy
	userhostPol, _, _, err := policy.GetEffectivePolicy(ctx, cr.rep, snapshot.SourceInfo{
		UserName: cr.rep.ClientOptions().Username,
		Host:     cr.rep.ClientOptions().Hostname,
	})
	if err != nil {
		return errors.Wrap(err, "unable to get user policy")
	}

	// TODO(stage-N): derived from whichever connectedRepo syncs last when more than one is ever actually
	// connected -- fine today since only LegacyRepoID exists, but needs a real per-N-repos decision
	// (explicit server-level config vs. min/max across repos) once a second repo can really connect.
	s.setMaxParallelSnapshotsLocked(userhostPol.UploadPolicy.MaxParallelSnapshots.OrDefault(1))

	for _, ss := range snapshotSources {
		sources[ss] = true
	}

	for _, pol := range policies {
		if pol.Target().Path != "" && pol.Target().Host != "" && pol.Target().UserName != "" {
			sources[pol.Target()] = true
		}
	}

	// copy existing sources to a map, from which we will remove sources that are found
	// in the repository
	oldSourceManagers := maps.Clone(cr.sourceManagers)

	for src := range sources {
		if sm, ok := oldSourceManagers[src]; ok {
			// pre-existing source, already has a manager
			delete(oldSourceManagers, src)
			sm.refreshStatus(ctx)
		} else {
			sm := newSourceManager(src, s, cr.id, cr.rep)
			cr.sourceManagers[src] = sm

			sm.start(ctx, s.isLocal(src, cr))
		}
	}

	// whatever is left in oldSourceManagers are managers for sources that don't exist anymore.
	// stop source manager for sources no longer in the repo.
	for _, sm := range oldSourceManagers {
		sm.stop(ctx)
	}

	for src, sm := range oldSourceManagers {
		sm.waitUntilStopped()
		delete(cr.sourceManagers, src)
	}

	s.refreshScheduler("sources refreshed")

	return nil
}

func (s *Server) isKnownUIRoute(path string) bool {
	return strings.HasPrefix(path, "/snapshots") ||
		strings.HasPrefix(path, "/policies") ||
		strings.HasPrefix(path, "/tasks") ||
		strings.HasPrefix(path, "/preferences") ||
		strings.HasPrefix(path, "/restore") ||
		strings.HasPrefix(path, "/files") ||
		strings.HasPrefix(path, "/about") ||
		strings.HasPrefix(path, "/repo") ||
		strings.HasPrefix(path, "/exclusions") ||
		strings.HasPrefix(path, "/spec")
}

// legacyUIPrefix is where the rebuilt UI was served while the old one was still in use; addresses under it
// are sent to the same page without the prefix.
const legacyUIPrefix = "/next"

func legacyUIRedirect(r *http.Request) (string, bool) {
	p := r.URL.Path
	if p != legacyUIPrefix && !strings.HasPrefix(p, legacyUIPrefix+"/") {
		return "", false
	}

	target := strings.TrimPrefix(p, legacyUIPrefix)
	if target == "" {
		target = "/"
	}

	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}

	return target, true
}

func (s *Server) patchIndexBytes(sessionID string, b []byte) []byte {
	if s.options.UITitlePrefix != "" {
		b = bytes.ReplaceAll(b, []byte("<title>"), []byte("<title>"+html.EscapeString(s.options.UITitlePrefix)))
	}

	if v := repo.BuildVersion; v != "" {
		b = bytes.ReplaceAll(b, []byte(`</title>`), []byte(" v"+html.EscapeString(repo.BuildVersion)+"</title>"))
		b = bytes.ReplaceAll(b, []byte(`<p class="version-info">Version `), []byte(`<p class="version-info">Version v`+html.EscapeString(repo.BuildVersion+" "+repo.BuildInfo+" ")))
	}

	csrfToken := s.generateCSRFToken(sessionID)

	// insert <meta name="kopia-csrf-token" content="..." /> just before closing head tag.
	b = bytes.ReplaceAll(b,
		[]byte(`</head>`),
		[]byte(`<meta name="kopia-csrf-token" content="`+csrfToken+`" /></head>`))

	return b
}

func maybeReadIndexBytes(fs http.FileSystem) []byte {
	rootFile, err := fs.Open("index.html")
	if err != nil {
		return nil
	}

	defer rootFile.Close() //nolint:errcheck

	rd, err := io.ReadAll(rootFile)
	if err != nil {
		return nil
	}

	return rd
}

// ServeStaticFiles configures HTTP handler that serves static files and dynamically patches index.html to embed CSRF token, etc.
func (s *Server) ServeStaticFiles(m *mux.Router, fs http.FileSystem) {
	h := http.FileServer(fs)

	// read bytes from 'index.html'.
	indexBytes := maybeReadIndexBytes(fs)

	m.PathPrefix("/").HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if target, ok := legacyUIRedirect(r); ok {
			http.Redirect(w, r, target, http.StatusMovedPermanently)

			return
		}

		if s.isKnownUIRoute(r.URL.Path) {
			r2 := new(http.Request)
			*r2 = *r
			r2.URL = new(url.URL)
			*r2.URL = *r.URL
			r2.URL.Path = "/"
			r = r2
		}

		rc := s.captureRequestContext(w, r)

		//nolint:contextcheck
		if !s.isAuthenticated(rc) {
			return
		}

		//nolint:contextcheck
		if !requireUIUser(rc.req.Context(), rc) {
			http.Error(w, `UI Access denied. See https://github.com/kopia/kopia/issues/880#issuecomment-798421751 for more information.`, http.StatusForbidden)
			return
		}

		if r.URL.Path == "/" && indexBytes != nil {
			var sessionID string

			if cookie, err := r.Cookie(kopiaSessionCookie); err == nil {
				// already in a session, likely a new tab was opened
				sessionID = cookie.Value
			} else {
				sessionID = uuid.NewString()

				http.SetCookie(w, &http.Cookie{
					Name:  kopiaSessionCookie,
					Value: sessionID,
					Path:  "/",
				})
			}

			http.ServeContent(w, r, "/", clock.Now(), bytes.NewReader(s.patchIndexBytes(sessionID, indexBytes)))

			return
		}

		h.ServeHTTP(w, r)
	})
}

// Options encompasses all API server options.
type Options struct {
	ConfigFile               string
	ConnectOptions           *repo.ConnectOptions
	RefreshInterval          time.Duration
	MaxConcurrency           int
	Authenticator            auth.Authenticator
	Authorizer               auth.Authorizer
	PasswordPersist          passwordpersist.Strategy
	AuthCookieSigningKey     string
	LogRequests              bool
	UIUser                   string // name of the user allowed to access the UI API
	UIPreferencesFile        string // name of the JSON file storing UI preferences
	ServerControlUser        string // name of the user allowed to access the server control API
	DisableCSRFTokenChecks   bool
	PersistentLogs           bool
	UITitlePrefix            string
	DebugScheduler           bool
	MinMaintenanceInterval   time.Duration
	EnableErrorNotifications bool
	NotifyTemplateOptions    notifytemplate.Options

	// EnableVerifier runs the backup health checks (freshness, failed files, sample verification, restore
	// of a random file) and notifies about failures.
	EnableVerifier bool
	// TaskHistory, when set, keeps tasks, their logs and snapshot errors permanently.
	TaskHistory *taskstore.Store
	// TaskHistoryRetention is how long finished tasks are kept (zero keeps them forever).
	TaskHistoryRetention time.Duration
	// TaskHistoryBackupFile, when set, receives a consistent copy of the history database regularly.
	TaskHistoryBackupFile string
}

// InitRepositoryFunc is a function that attempts to connect to/open repository.
type InitRepositoryFunc func(ctx context.Context) (repo.Repository, error)

func (s *Server) setInitRepositoryTaskID(id, taskID string) {
	s.initTaskMutex.Lock()
	defer s.initTaskMutex.Unlock()

	s.initRepositoryTaskID[id] = taskID
}

func (s *Server) getInitRepositoryTaskID(id string) string {
	s.initTaskMutex.Lock()
	defer s.initTaskMutex.Unlock()

	return s.initRepositoryTaskID[id]
}

// InitRepositoryAsync starts a task that initializes the repository by invoking the provided callback
// and initializes the repository when done. The initializer may return nil to indicate there
// is no repository configured.
func (s *Server) InitRepositoryAsync(ctx context.Context, id, mode string, initializer InitRepositoryFunc, wait bool) (string, error) {
	var wg sync.WaitGroup

	var taskID string

	wg.Add(1)

	//nolint:errcheck
	go s.taskmgr.Run(ctx, id, "Repository", mode, func(ctx context.Context, ctrl uitask.Controller) error {
		// we're still holding a lock, until wg.Done(), so no lock around this is needed.
		taskID = ctrl.CurrentTaskID()
		s.setInitRepositoryTaskID(id, taskID)
		wg.Done()

		defer s.setInitRepositoryTaskID(id, "")

		return runCancelable(ctx, ctrl, func(cctx context.Context) error {
			endWatch := s.watchRepositoryOpen(ctx, id)

			// run initializer in cancelable context.
			rep, err := initializer(cctx)

			endWatch(err == nil && cctx.Err() == nil)

			if cctx.Err() != nil {
				// context canceled
				return errors.New("operation has been canceled")
			}

			if err != nil {
				return errors.Wrap(err, "error opening repository")
			}

			if rep == nil {
				userLog(ctx).Info("Repository not configured.")

				if err = s.DisconnectRepo(ctx, id); err != nil {
					return errors.Wrap(err, "error disconnecting repository")
				}
			} else if err = s.ConnectRepo(ctx, id, rep); err != nil {
				return errors.Wrap(err, "error connecting to repository")
			}

			return nil
		})
	})

	wg.Wait()

	if wait {
		if ti, ok := s.taskmgr.WaitForTask(ctx, taskID, -1); ok {
			return taskID, ti.Error
		}
	}

	return taskID, nil
}

// RetryInitRepository wraps provided initialization function with retries until the context gets canceled.
func RetryInitRepository(initialize InitRepositoryFunc) InitRepositoryFunc {
	return func(ctx context.Context) (repo.Repository, error) {
		nextSleepTime := retryInitRepositorySleepOnError

		// async connection - keep trying to open repository until context gets canceled.
		for {
			if cerr := ctx.Err(); cerr != nil {
				// context canceled, bail
				//nolint:wrapcheck
				return nil, cerr
			}

			rep, rerr := initialize(ctx)
			if rerr == nil {
				return rep, nil
			}

			userLog(ctx).Warnf("unable to open repository: %v, will keep trying until canceled. Sleeping for %v", rerr, nextSleepTime)

			if !clock.SleepInterruptibly(ctx, nextSleepTime) {
				return nil, ctx.Err()
			}

			nextSleepTime *= 2
			if nextSleepTime > maxRetryInitRepositorySleepOnError {
				nextSleepTime = maxRetryInitRepositorySleepOnError
			}
		}
	}
}

// savedWithoutID says a snapshot was written to the repository but its result carries no snapshot ID, which is
// always a bug: the result cannot be linked, recorded or verified without it.
func savedWithoutID(r *notifydata.ManifestWithError) bool {
	return r.Saved && r.Manifest.ID == ""
}

func (s *Server) runSnapshotTask(ctx context.Context, id string, src snapshot.SourceInfo, rep repo.Repository, willExhaustRetriesOnFailure bool, inner func(ctx context.Context, ctrl uitask.Controller, result *notifydata.ManifestWithError) error) error {
	if !s.beginUpload(ctx, src) {
		return nil
	}

	var result notifydata.ManifestWithError

	result.Manifest.Source = src

	defer s.endUpload(ctx, src, &result)

	var taskID string

	started := clock.Now()

	err := errors.Wrap(s.executeScheduledTask(ctx, func() {}, willExhaustRetriesOnFailure,
		func(ctx context.Context) error {
			return s.taskmgr.Run(
				ctx,
				id,
				"Snapshot",
				fmt.Sprintf("%v at %v", src, clock.Now().Format(time.RFC3339)),
				func(ctx context.Context, ctrl uitask.Controller) error {
					taskID = ctrl.CurrentTaskID()

					return inner(ctx, ctrl, &result)
				})
		},
		notifyhub.Event{ID: notifyhub.EventFailed, RepoID: id, Source: src.Path},
	), "snapshot task")
	if err != nil {
		result.Error = err.Error()
		// RetryInProgress suppresses this failure's contribution to notification severity while an
		// automatic retry is already queued (docs/retry-tiers.md) -- see OverallStatusCode.
		result.RetryInProgress = !willExhaustRetriesOnFailure
	}

	if savedWithoutID(&result) {
		userLog(ctx).Errorf("BUG: snapshot of %v was saved but its result has no snapshot ID", src)
	}

	s.recordSnapshotResult(ctx, taskID, src, &result.Manifest)

	// nothing changed, so nothing was saved (result.Manifest.ID is empty) -- a sample/full AfterSnapshotVerify
	// still has real, existing data worth re-checking, so verify the previous (unchanged) snapshot instead;
	// verifyNewData itself skips AfterSnapshotVerifyNew in that case, since there is nothing new to check.
	verifyManifest := &result.Manifest
	if err == nil && !result.Saved && result.Previous != nil {
		verifyManifest = result.Previous
	}

	s.verifyNewData(ctx, id, rep, verifyManifest, result.Saved, err)

	if err == nil {
		var failedCount, totalFiles int64

		if rs := result.Manifest.RootEntry; rs != nil && rs.DirSummary != nil {
			failedCount, totalFiles = int64(failedFiles(&result.Manifest, s.ignored)), rs.DirSummary.TotalFileCount
		}

		s.emitSnapshotSuccess(ctx, id, src.Path, failedCount, totalFiles, clock.Now().Sub(started))
	}

	return err
}

func (s *Server) runMaintenanceTask(ctx context.Context, id string, dr repo.DirectRepository) error {
	// maintenanceCycleLabel predicts which cycle ModeAuto is about to resolve to, so the task can be labeled
	// up front -- the real decision only happens deep inside maintenance.RunExclusive (unexported shouldRun),
	// by which point the task's description is already fixed and there's no API to change it afterward. A
	// schedule change racing this read could make the label stale, but it never affects which cycle actually
	// runs -- ModeAuto still resolves for real, independently, inside RunExclusive below.
	description := "Periodic maintenance (" + maintenanceCycleLabel(ctx, dr) + ")"
	started := clock.Now()

	// a sleeping Mac drops the NAS connection and the maintenance run stalls for the whole nap -- the same
	// failure mode runSnapshotVerify already guards against. executeScheduledTask owns keeping the Mac awake
	// for this, same as it does for Snapshot/Verify; Maintenance has no retry tier (docs/retry-tiers.md), so
	// it always passes willExhaustRetriesOnFailure=true and is never suppressed on that basis -- it still
	// gets the sleep-wake-grace suppression every kind shares.
	err := s.executeScheduledTask(ctx, func() {}, true,
		func(ctx context.Context) error {
			return s.taskmgr.Run(ctx, id, "Maintenance", description, func(ctx context.Context, ctrl uitask.Controller) error {
				return runCancelable(ctx, ctrl, func(ctx context.Context) error {
					runErr := repo.DirectWriteSession(ctx, dr, repo.WriteSessionOptions{
						Purpose: "periodicMaintenance",
					}, func(ctx context.Context, w repo.DirectRepositoryWriter) error {
						return snapshotmaintenance.Run(ctx, w, maintenance.ModeAuto, false, maintenance.SafetyFull)
					})

					// whatever subtasks actually ran (GC, pack/content rewrite, index compaction, log cleanup, ...)
					// already recorded their own stats into the maintenance schedule -- surface those on the task
					// instead of adding separate, parallel counter-reporting into each subtask.
					ctrl.ReportCounters(maintenanceStatsCounters(ctx, dr, started))

					// a byproduct of this run only when its full-delete-blobs step actually ran (e.g. the quick cycle
					// doesn't have one) -- see recordPendingDeleteFromMaintenance for why this is the real number to
					// show as "pending delete" instead of approximating it from two separately-stale reads.
					recordPendingDeleteFromMaintenance(ctx, id, dr, started)

					return runErr
				})
			})
		},
		notifyhub.Event{ID: notifyhub.EventMaint, RepoID: id, Problem: notifyhub.ProblemMaintFailed},
	)
	if ctx.Err() == nil && err == nil {
		s.emit(ctx, notifyhub.Event{ID: notifyhub.EventMaint, RepoID: id, Problem: notifyhub.ProblemMaintFailed, Recovered: true})
	}

	return errors.Wrap(err, "unable to run maintenance")
}

// maintenanceCycleLabel mirrors maintenance.shouldRun (unexported) just enough to predict "full", "quick" or
// "periodic" (nothing due, or a lookup failed) from already-exported building blocks. It's a prediction, not
// the decision itself -- see the comment above its one call site.
func maintenanceCycleLabel(ctx context.Context, dr repo.DirectRepository) string {
	p, err := maintenance.GetParams(ctx, dr)
	if err != nil || p.Owner != dr.ClientOptions().UsernameAtHost() {
		return "periodic"
	}

	s, err := maintenance.GetSchedule(ctx, dr)
	if err != nil {
		return "periodic"
	}

	// full is checked first: due-for-full implies due-for-quick too, and full does strictly more. Labeled
	// "GC" rather than "full": a full cycle always starts with snapshot GC (snapshotmaintenance.go), so
	// that's the recognizable, meaningful name for what it does.
	if p.FullCycle.Enabled && !dr.Time().Before(s.NextFullMaintenanceTime) {
		return "GC"
	}

	if p.QuickCycle.Enabled && !dr.Time().Before(s.NextQuickMaintenanceTime) {
		return "quick"
	}

	return "periodic"
}

// maintenanceStatsCounters turns every maintenance subtask's stats, for a run that started no earlier than
// runStart (i.e. as part of this invocation), into UI counters. It decodes maintenance.RunInfo.Extra
// generically by its JSON shape rather than switching on each maintenancestats.Kind type, so a newly added
// stats field -- or a whole new maintenance subtask -- shows up without this needing to know its shape ahead
// of time. Non-numeric fields (bools, strings, timestamps) are skipped; there's no sensible way to show them
// as a counter.
func maintenanceStatsCounters(ctx context.Context, dr repo.DirectRepository, runStart time.Time) map[string]uitask.CounterValue {
	schedule, err := maintenance.GetSchedule(ctx, dr)
	if err != nil {
		return nil
	}

	counters := map[string]uitask.CounterValue{}

	for taskType, runs := range schedule.Runs {
		if len(runs) == 0 {
			continue
		}

		latest := runs[0] // newest first, see Schedule.ReportRun
		if !latest.Success || latest.Start.Before(runStart) {
			continue
		}

		label := humanizeMaintenanceWords(string(taskType), "-")

		for _, extra := range latest.Extra {
			var fields map[string]any
			if json.Unmarshal(extra.Data, &fields) != nil {
				continue
			}

			for name, v := range fields {
				n, ok := v.(float64)
				if !ok {
					continue
				}

				units := ""
				if strings.HasSuffix(name, "Size") {
					units = "bytes"
				}

				counters[label+": "+humanizeMaintenanceFieldName(name)] = uitask.CounterValue{Value: int64(n), Units: units}
			}
		}
	}

	return counters
}

// recordPendingDeleteFromMaintenance caches how many bytes of real, verified garbage kopia's own full
// maintenance found in storage but held back this run under the safety-age window --
// TaskDeleteOrphanedBlobsFull's RetainedTotalSize, read the same generic way maintenanceStatsCounters
// reads every subtask's stats. That's the number worth showing as "pending delete": storage
// full-delete-blobs has already confirmed is garbage and intends to delete, just not yet, rather than a
// figure approximated client-side from two separately-stale reads (a live content-index read and a cached
// blob-storage scan, computed at different times). A no-op when full-delete-blobs didn't run as part of
// this invocation (e.g. only the quick cycle was due).
func recordPendingDeleteFromMaintenance(ctx context.Context, id string, dr repo.DirectRepository, runStart time.Time) {
	schedule, err := maintenance.GetSchedule(ctx, dr)
	if err != nil {
		return
	}

	runs := schedule.Runs[maintenance.TaskDeleteOrphanedBlobsFull]
	if len(runs) == 0 {
		return
	}

	latest := runs[0] // newest first, see Schedule.ReportRun
	if !latest.Success || latest.Start.Before(runStart) {
		return
	}

	for _, extra := range latest.Extra {
		var fields map[string]any
		if json.Unmarshal(extra.Data, &fields) != nil {
			continue
		}

		if v, ok := fields["retainedTotalSize"].(float64); ok {
			recordPendingDelete(ctx, id, dr, int64(v), clock.Now())
			return
		}
	}
}

// humanizeMaintenanceWords turns a sep-separated identifier ("snapshot-gc") into a label ("Snapshot GC"),
// capitalizing short (<=2 letter) words fully since they're usually acronyms (gc, io, ...).
func humanizeMaintenanceWords(s, sep string) string {
	words := strings.Split(s, sep)
	for i, w := range words {
		if len(w) <= 2 {
			words[i] = strings.ToUpper(w)
		} else {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}

	return strings.Join(words, " ")
}

// humanizeMaintenanceFieldName turns a camelCase JSON field name ("unreferencedContentSize") into a label
// ("Unreferenced Content Size").
func humanizeMaintenanceFieldName(s string) string {
	var b strings.Builder

	for i, r := range s {
		switch {
		case i == 0:
			b.WriteString(strings.ToUpper(string(r)))
		case r >= 'A' && r <= 'Z':
			b.WriteByte(' ')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}

// +checklocksread:s.serverMutex
func (s *Server) isLocal(src snapshot.SourceInfo, cr *connectedRepo) bool {
	return cr.rep.ClientOptions().Hostname == src.Host && !cr.rep.ClientOptions().ReadOnly
}

// getOrCreateSourceManager, deleteSourceManager and snapshotAllSourceManagers take the connected-repo id
// their caller resolved (see requestContext.repoID) instead of always resolving LegacyRepoID themselves.
func (s *Server) getOrCreateSourceManager(ctx context.Context, id string, src snapshot.SourceInfo) *sourceManager {
	s.serverMutex.Lock()
	defer s.serverMutex.Unlock()

	cr := s.repos[id]

	if cr.sourceManagers[src] == nil {
		userLog(ctx).Debugf("creating source manager for %v", src)
		sm := newSourceManager(src, s, cr.id, cr.rep)
		cr.sourceManagers[src] = sm

		sm.start(ctx, s.isLocal(src, cr))
	}

	return cr.sourceManagers[src]
}

func (s *Server) deleteSourceManager(ctx context.Context, id string, src snapshot.SourceInfo) bool {
	s.serverMutex.Lock()

	var sm *sourceManager

	if cr := s.repos[id]; cr != nil {
		sm = cr.sourceManagers[src]
		delete(cr.sourceManagers, src)
	}

	s.serverMutex.Unlock()

	if sm == nil {
		return false
	}

	sm.stop(ctx)
	sm.waitUntilStopped()

	return true
}

func (s *Server) snapshotAllSourceManagers(id string) map[snapshot.SourceInfo]*sourceManager {
	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	cr := s.repos[id]
	if cr == nil {
		return map[snapshot.SourceInfo]*sourceManager{}
	}

	return maps.Clone(cr.sourceManagers)
}

func (s *Server) getSchedulerItems(ctx context.Context, now time.Time) []scheduler.Item {
	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	var result []scheduler.Item

	s.nextRefreshTimeLock.Lock()
	nrt := s.nextRefreshTime
	s.nextRefreshTimeLock.Unlock()

	// add a scheduled item to refresh all sources and policies
	result = append(result, scheduler.Item{
		Description: "refresh",
		Trigger:     s.refreshAsync,
		NextTime:    nrt,
	})

	// add a maintenance item, and next snapshot/verify times for all local sources, for every connected repo
	for _, cr := range s.repos {
		if cr.maint != nil {
			// If we have a direct repository, add an item to run maintenance.
			// If we're the owner then nextMaintenanceTime will be zero.
			if nextMaintenanceTime := cr.maint.nextMaintenanceTime(); !nextMaintenanceTime.IsZero() {
				result = append(result, scheduler.Item{Description: "maintenance", NextTime: nextMaintenanceTime, Trigger: cr.maint.trigger})
			}
		}

		for _, sm := range cr.sourceManagers {
			if !s.isLocal(sm.src, cr) {
				continue
			}

			if nst, ok := sm.getNextSnapshotTime(); ok {
				result = append(result, scheduler.Item{Description: fmt.Sprintf("snapshot %q", sm.src.Path), NextTime: nst, Trigger: sm.scheduleAutomaticSnapshot})
			} else {
				userLog(ctx).Debugf("no snapshot scheduled for %v %v %v", sm.src, nst, now)
			}

			if nvt, ok := sm.getNextVerifyTime(); ok {
				result = append(result, scheduler.Item{Description: fmt.Sprintf("verify %q", sm.src.Path), NextTime: nvt, Trigger: sm.scheduleAutomaticVerify})
			}
		}
	}

	return result
}

func (s *Server) refreshScheduler(reason string) {
	select {
	case s.schedulerRefresh <- reason:
	default:
	}
}

func (s *Server) lastVerificationTime(id string, src snapshot.SourceInfo, mode string) (time.Time, bool) {
	if s.options.TaskHistory == nil {
		return time.Time{}, false
	}

	t, ok, err := s.options.TaskHistory.LastVerificationOfSource(id, src.String(), mode)
	if err != nil {
		return time.Time{}, false
	}

	return t, ok
}

// New creates a Server.
// The server will manage sources for a given username@hostname.
func New(ctx context.Context, options *Options) (*Server, error) {
	if options.Authorizer == nil {
		return nil, errors.New("missing authorizer")
	}

	if options.PasswordPersist == nil {
		return nil, errors.New("missing password persistence")
	}

	if options.AuthCookieSigningKey == "" {
		// generate random signing key
		options.AuthCookieSigningKey = uuid.New().String()
	}

	s := &Server{
		rootctx:              ctx,
		options:              *options,
		repos:                map[string]*connectedRepo{},
		initRepositoryTaskID: map[string]string{},
		maxParallelSnapshots: 1,
		grpcServerState:      makeGRPCServerState(options.MaxConcurrency),
		authenticator:        options.Authenticator,
		authorizer:           options.Authorizer,
		taskmgr:              uitask.NewManager(options.PersistentLogs),
		authCookieSigningKey: []byte(options.AuthCookieSigningKey),
		nextRefreshTime:      clock.Now().Add(options.RefreshInterval),
		schedulerRefresh:     make(chan string, 1),
	}

	s.taskmgr.StallTimeout = s.storageStallTimeout

	s.parallelSnapshotsChanged = sync.NewCond(&s.parallelSnapshotsMutex)

	s.setupIgnoredErrors(ctx)
	s.setupExclusions(ctx)
	s.setupNotifications(ctx)

	if s.notifyHub != nil {
		go s.notifyHub.RunSummaries(ctx)
	}

	if options.TaskHistory != nil {
		if err := s.taskmgr.SetHistory(options.TaskHistory); err != nil {
			return nil, errors.Wrap(err, "unable to use task history")
		}

		go s.maintainTaskHistory(ctx)
	}

	go s.watchForSleep(ctx)

	// The scheduler runs for the whole process lifetime (stopped only by Close), not 1:1 with a single
	// repo's connection -- multiple repos share it, and it must already be running before the first
	// ConnectRepo call so getSchedulerItems picks up that repo's items without a restart.
	// Safe to start with zero repos connected: getSchedulerItems degrades to just the "refresh" item
	// (refreshLocked no-ops with s.rep == nil), and the scheduler sleeps until the next refreshScheduler
	// call or its 8h idle ceiling, whichever comes first.
	s.sched = scheduler.Start(context.WithoutCancel(ctx), s.getSchedulerItems, scheduler.Options{
		TimeNow:        clock.Now,
		Debug:          options.DebugScheduler,
		RefreshChannel: s.schedulerRefresh,
	})

	return s, nil
}

// Close stops the scheduler and releases process-lifetime resources. Unlike DisconnectRepo,
// which tear down one repo's connection, Close shuts the Server down entirely and must only be called once,
// after every repo has been disconnected.
func (s *Server) Close(ctx context.Context) error {
	s.sched.Stop()

	return nil
}
