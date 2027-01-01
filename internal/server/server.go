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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/cache"
	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/mount"
	"github.com/kopia/kopia/internal/notifyhub"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/rules"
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

	// the snapshots finished since the last report, per target: each target's report goes out through its own
	// notification profiles.
	// +checklocks:parallelSnapshotsMutex
	pendingMultiSnapshotStatus map[string]notifydata.MultiSnapshotStatus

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
	// rules holds the Backup Rules (Exclude/Include/Ignore errors), nil when there is no preferences file.
	rules *rules.Store

	taskmgr              *uitask.Manager
	authCookieSigningKey []byte

	// channel to which we can post to trigger scheduler re-evaluation.
	schedulerRefresh chan string

	// +checklocks:serverMutex
	sched *scheduler.Scheduler

	nextRefreshTimeLock sync.Mutex

	// +checklocks:nextRefreshTimeLock
	nextRefreshTime time.Time

	nextFutureTasksTimeLock sync.Mutex

	// +checklocks:nextFutureTasksTimeLock
	nextFutureTasksTime time.Time

	// taskSched is the single, centralized admission/execution engine for every Snapshot, Verify, and
	// Maintenance attempt -- see task_scheduler.go. Constructed once in New(), alongside sched below, and
	// stopped once in Close(). Connecting/disconnecting a repo (setRepositoryLocked) tells it to drop that
	// repo's state via DropRepo; it is never itself reconstructed per repo.
	taskSched *taskScheduler

	// repos holds every connected repository, keyed by repo ID. This is now the sole owner of rep,
	// sourceManagers, mounts and snapVerifs -- the real collision-risk state the multi-repo investigation
	// flagged (SourceInfo/object.ID have no repo discriminator of their own). verify stays in its own
	// per-id registry instead -- see Server.verify's doc comment for the deadlock risk that keeps it out
	// of this map. maint (srvMaintenance) is gone entirely -- Maintenance is just another Task through
	// taskSched now, like Snapshot/Verify. See multi-repo-implementation-plan.md.
	// +checklocks:serverMutex
	repos map[string]*connectedRepo

	grpcServerState
}

// connectedRepo holds the state specific to one connected repository. sourceManagers, mounts and
// snapVerifs are nested here (rather than keyed server-wide by a new composite {repo, SourceInfo}/
// {repo, object.ID} type) so that two different repos producing the same SourceInfo or object.ID can never
// collide, and so a per-repo teardown is just dropping the whole struct. verify is the one exception, kept
// per-id in its own verifierRegistry instead (see Server.verify's doc comment): unlike snapVerifs,
// currentVerifier is sometimes called from code that already holds serverMutex as a writer, where an
// RLock to resolve this map would deadlock.
type connectedRepo struct {
	id  string
	rep repo.Repository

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

// connectedRepoIDs lists the ids of the targets that are connected now.
func (s *Server) connectedRepoIDs() []string {
	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	ids := make([]string, 0, len(s.repos))
	for id, cr := range s.repos {
		if cr != nil && cr.rep != nil {
			ids = append(ids, id)
		}
	}

	sort.Strings(ids)

	return ids
}

// knownRepoIDs lists the ids of every registered target, connected or not, and of any connected one the registry
// does not know.
func (s *Server) knownRepoIDs() []string {
	seen := map[string]bool{}

	if s.options.LocalDB != nil {
		if entries, err := s.options.LocalDB.Repos(); err == nil {
			for _, e := range entries {
				seen[e.ID] = true
			}
		}
	}

	for _, id := range s.connectedRepoIDs() {
		seen[id] = true
	}

	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}

	sort.Strings(ids)

	return ids
}

// registerRepoAPI registers h for one target's own data, at /api/v1/repos/{repoID}/... only. The request names its
// target; there is no default one. The same path without a target is registered to refuse with a clear message,
// so a client that forgot the target gets told so instead of a 404.
func (s *Server) registerRepoAPI(m *mux.Router, path string, h http.HandlerFunc, methods ...string) {
	m.HandleFunc("/api/v1/repos/{repoID}"+strings.TrimPrefix(path, "/api/v1"), h).Methods(methods...)
	m.HandleFunc(path, s.noTarget).Methods(methods...)
}

// registerAppAPI registers h for something that belongs to the whole server and needs no target (the list of
// targets, tasks across all of them, the rule and template stores, ...), at path. It is also reachable nested
// under /api/v1/repos/{repoID}/..., which is what lets one client bound to a target use a single URL form;
// a handler that cares (the task list, the target-level rules) reads the target from there.
func registerAppAPI(m *mux.Router, path string, h http.HandlerFunc, methods ...string) {
	m.HandleFunc(path, h).Methods(methods...)
	m.HandleFunc("/api/v1/repos/{repoID}"+strings.TrimPrefix(path, "/api/v1"), h).Methods(methods...)
}

// noTarget answers a request for one target's data that did not say which target.
func (s *Server) noTarget(w http.ResponseWriter, r *http.Request) {
	s.requireAuth(csrfTokenNotRequired, func(ctx context.Context, rc requestContext) {
		rc.w.Header().Set("Content-Type", "application/json")
		rc.w.WriteHeader(http.StatusBadRequest)

		_ = json.NewEncoder(rc.w).Encode(&serverapi.ErrorResponse{
			Code:  serverapi.ErrorNoTarget,
			Error: "no target given: this is a request for one target's data, use /api/v1/repos/{repoID}" + strings.TrimPrefix(rc.req.URL.Path, "/api/v1"),
		})
	})(w, r)
}

// SetupHTMLUIAPIHandlers registers API requests required by the HTMLUI.
func (s *Server) SetupHTMLUIAPIHandlers(m *mux.Router) {
	// sources
	s.registerRepoAPI(m, "/api/v1/sources", s.handleUI(handleSourcesList), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/sources", s.handleUI(handleSourcesCreate), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/sources/remember", s.handleUI(handleSourcesRemember), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/sources/upload", s.handleUI(handleUpload), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/sources/cancel", s.handleUI(handleCancel), http.MethodPost)
	registerAppAPI(m, "/api/v1/sources/verifications", s.handleUIPossiblyNotConnected(handleSourceVerifications), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/sources/unassign", s.handleUI(handleSourcesUnassign), http.MethodPost)
	registerAppAPI(m, "/api/v1/sources-all", s.handleUIPossiblyNotConnected(handleSourcesAllList), http.MethodGet)
	// Forgetting a source is repo-agnostic, like listing them all -- it only ever touches LocalDB, never a
	// specific connected repo, so it's registered once here rather than through registerAPI's per-repo
	// {repoID} alias.
	m.HandleFunc("/api/v1/sources/forget", s.handleUIPossiblyNotConnected(handleSourcesForget)).Methods(http.MethodPost)

	// snapshots
	s.registerRepoAPI(m, "/api/v1/snapshots", s.handleUI(handleListSnapshots), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/snapshots/storage-stats", s.handleUI(handleSnapshotStorageStats), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/snapshots/task", s.handleUI(handleSnapshotTask), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/snapshots/diff", s.handleUI(handleSnapshotDiff), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/snapshots/verify", s.handleUI(handleSnapshotsVerify), http.MethodPost)
	registerAppAPI(m, "/api/v1/verifies/queued", s.handleUIPossiblyNotConnected(handleQueuedVerifies), http.MethodGet)
	registerAppAPI(m, "/api/v1/verifies/queued/cancel", s.handleUIPossiblyNotConnected(handleCancelQueuedVerify), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/snapshots/verifications", s.handleUI(handleSnapshotVerifications), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/snapshots/verifications/{id}/failures", s.handleUI(handleVerificationFailures), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/snapshots/delete", s.handleUI(handleDeleteSnapshots), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/snapshots/edit", s.handleUI(handleEditSnapshots), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/policy", s.handleUI(handlePolicyGet), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/policy", s.handleUI(handlePolicyPut), http.MethodPut)
	s.registerRepoAPI(m, "/api/v1/policy", s.handleUI(handlePolicyDelete), http.MethodDelete)
	s.registerRepoAPI(m, "/api/v1/policy/resolve", s.handleUI(handlePolicyResolve), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/policies", s.handleUI(handlePolicyList), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/refresh", s.handleUI(handleRefresh), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/objects/{objectID}", s.requireAuth(csrfTokenNotRequired, handleObjectGet), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/objects/{objectID}/open", s.handleUI(handleObjectOpen), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/restore", s.handleUI(handleRestore), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/estimate", s.handleUI(handleEstimate), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/paths/resolve", s.handleUI(handlePathResolve), http.MethodPost)
	registerAppAPI(m, "/api/v1/paths/list", s.handleUIPossiblyNotConnected(handlePathList), http.MethodPost)
	registerAppAPI(m, "/api/v1/paths/create", s.handleUIPossiblyNotConnected(handlePathCreate), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/cli", s.handleUI(handleCLIInfo), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/repo/status", s.handleUIPossiblyNotConnected(handleRepoStatus), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/repo/storage-usage", s.handleUI(handleRepoStorageUsage), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/repo/content-stats", s.handleUI(handleRepoContentStats), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/repo/pending-delete", s.handleUI(handleRepoPendingDelete), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/verify/status", s.handleUIPossiblyNotConnected(handleVerifyStatus), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/verify/run", s.handleUI(handleVerifyRun), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/verify/failing/dismiss", s.handleUI(handleVerifyDismiss), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/verify/checks/dismiss", s.handleUI(handleVerifyChecksDismiss), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/verify/test-notification", s.handleUI(handleVerifyTestNotification), http.MethodPost)
	registerAppAPI(m, "/api/v1/exclusions", s.handleUIPossiblyNotConnected(handleExclusionsList), http.MethodGet)
	registerAppAPI(m, "/api/v1/exclusions", s.handleUIPossiblyNotConnected(handleExclusionsAdd), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/exclusions/net", s.handleUI(handleExclusionsNet), http.MethodGet)
	registerAppAPI(m, "/api/v1/exclusions/covered", s.handleUIPossiblyNotConnected(handleExclusionsCovered), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/exclusions/preview", s.handleUI(handleExclusionsPreview), http.MethodPost)
	registerAppAPI(m, "/api/v1/exclusions/{id}", s.handleUIPossiblyNotConnected(handleExclusionsRemove), http.MethodDelete)
	registerAppAPI(m, "/api/v1/exclusions/{id}", s.handleUIPossiblyNotConnected(handleExclusionsEdit), http.MethodPut)
	registerAppAPI(m, "/api/v1/exclusions/{id}/move", s.handleUIPossiblyNotConnected(handleExclusionsMove), http.MethodPut)
	registerAppAPI(m, "/api/v1/exclusions/{id}/restore", s.handleUIPossiblyNotConnected(handleExclusionsRestore), http.MethodPost)
	registerAppAPI(m, "/api/v1/exclusions/respect-upstream", s.handleUIPossiblyNotConnected(handleExclusionsRespectUpstreamGet), http.MethodGet)
	registerAppAPI(m, "/api/v1/exclusions/respect-upstream", s.handleUIPossiblyNotConnected(handleExclusionsRespectUpstreamSet), http.MethodPut)
	registerAppAPI(m, "/api/v1/policy-templates", s.handleUIPossiblyNotConnected(handlePolicyTemplatesGet), http.MethodGet)
	registerAppAPI(m, "/api/v1/policy-templates", s.handleUIPossiblyNotConnected(handlePolicyTemplatesPut), http.MethodPut)
	registerAppAPI(m, "/api/v1/databases", s.handleUIPossiblyNotConnected(handleDatabasesList), http.MethodGet)
	registerAppAPI(m, "/api/v1/caches", s.handleUIPossiblyNotConnected(handleCachesList), http.MethodGet)
	registerAppAPI(m, "/api/v1/caches/clear", s.handleUIPossiblyNotConnected(handleCacheClear), http.MethodPost)
	registerAppAPI(m, "/api/v1/databases/compact", s.handleUIPossiblyNotConnected(handleDatabaseCompact), http.MethodPost)
	registerAppAPI(m, "/api/v1/databases/check", s.handleUIPossiblyNotConnected(handleDatabaseCheck), http.MethodPost)
	registerAppAPI(m, "/api/v1/policy-templates/list", s.handleUIPossiblyNotConnected(handlePolicyTemplatesList), http.MethodGet)
	registerAppAPI(m, "/api/v1/policy-templates", s.handleUIPossiblyNotConnected(handlePolicyTemplatesCreate), http.MethodPost)
	registerAppAPI(m, "/api/v1/policy-templates", s.handleUIPossiblyNotConnected(handlePolicyTemplatesDelete), http.MethodDelete)
	s.registerRepoAPI(m, "/api/v1/policy-pairs", s.handleUI(handlePolicyPairGet), http.MethodGet)
	registerAppAPI(m, "/api/v1/policy-pairs/list", s.handleUIPossiblyNotConnected(handlePolicyPairsList), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/policy-pairs/templates", s.handleUI(handlePolicyPairSetTemplates), http.MethodPut)
	registerAppAPI(m, "/api/v1/ignored-errors", s.handleUIPossiblyNotConnected(handleIgnoredErrorsList), http.MethodGet)
	registerAppAPI(m, "/api/v1/ignored-errors", s.handleUIPossiblyNotConnected(handleIgnoredErrorsAdd), http.MethodPost)
	registerAppAPI(m, "/api/v1/ignored-errors/{id}", s.handleUIPossiblyNotConnected(handleIgnoredErrorsRemove), http.MethodDelete)
	registerAppAPI(m, "/api/v1/ignored-errors/{id}", s.handleUIPossiblyNotConnected(handleIgnoredErrorsEdit), http.MethodPut)
	registerAppAPI(m, "/api/v1/rules/status", s.handleUIPossiblyNotConnected(handleRulesStatus), http.MethodPost)
	registerAppAPI(m, "/api/v1/rules/overlap", s.handleUIPossiblyNotConnected(handleRulesOverlap), http.MethodPost)
	registerAppAPI(m, "/api/v1/notifications/destinations", s.handleUIPossiblyNotConnected(handleNotificationDestinationsGet), http.MethodGet)
	registerAppAPI(m, "/api/v1/notifications/destinations", s.handleUIPossiblyNotConnected(handleNotificationDestinationsPut), http.MethodPut)
	registerAppAPI(m, "/api/v1/notifications/destinations/{id}/test", s.handleUIPossiblyNotConnected(handleNotificationDestinationTest), http.MethodPost)
	registerAppAPI(m, "/api/v1/notifications/smtp-test", s.handleUIPossiblyNotConnected(handleNotificationSMTPTest), http.MethodPost)
	registerAppAPI(m, "/api/v1/notifications/preview", s.handleUIPossiblyNotConnected(handleNotificationPreview), http.MethodGet)
	registerAppAPI(m, "/api/v1/notifications/log", s.handleUIPossiblyNotConnected(handleNotificationLog), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/search-range", s.handleUI(handleSearchRange), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/search", s.handleUI(handleSearchStart), http.MethodPost)
	registerAppAPI(m, "/api/v1/search/{id}", s.handleUIPossiblyNotConnected(handleSearchStatus), http.MethodGet)
	registerAppAPI(m, "/api/v1/search/{id}", s.handleUIPossiblyNotConnected(handleSearchCancel), http.MethodDelete)
	s.registerRepoAPI(m, "/api/v1/repo/sync", s.handleUI(handleRepoSync), http.MethodPost)
	registerAppAPI(m, "/api/v1/repo/exists", s.handleUIPossiblyNotConnected(handleRepoExists), http.MethodPost)
	registerAppAPI(m, "/api/v1/repo/s3/bucket", s.handleUIPossiblyNotConnected(handleCreateS3Bucket), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/repo/description", s.handleUI(handleRepoSetDescription), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/repo/disconnect", s.handleUI(handleRepoDisconnect), http.MethodPost)
	registerAppAPI(m, "/api/v1/repos", s.handleUIPossiblyNotConnected(handleReposList), http.MethodGet)
	registerAppAPI(m, "/api/v1/repos", s.handleUIPossiblyNotConnected(handleReposAdd), http.MethodPost)
	registerAppAPI(m, "/api/v1/repos/create", s.handleUIPossiblyNotConnected(handleReposCreate), http.MethodPost)
	// Not registerAPI: its own path already contains {repoID} as the registry entry being removed, and
	// registerAPI's own nested-alias form would otherwise duplicate that same variable name in one route.
	m.HandleFunc("/api/v1/repos/{repoID}", s.handleUIPossiblyNotConnected(handleReposRemove)).Methods(http.MethodDelete)
	m.HandleFunc("/api/v1/repos/{repoID}", s.handleUIPossiblyNotConnected(handleReposUpdate)).Methods(http.MethodPatch)
	registerAppAPI(m, "/api/v1/repo/algorithms", s.handleUIPossiblyNotConnected(handleRepoSupportedAlgorithms), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/repo/throttle", s.handleUI(handleRepoGetThrottle), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/repo/throttle", s.handleUI(handleRepoSetThrottle), http.MethodPut)

	s.registerRepoAPI(m, "/api/v1/mounts", s.handleUI(handleMountCreate), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/mounts/{rootObjectID}/open", s.handleUI(handleMountOpen), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/mounts/{rootObjectID}", s.handleUI(handleMountDelete), http.MethodDelete)
	s.registerRepoAPI(m, "/api/v1/mounts/{rootObjectID}", s.handleUI(handleMountGet), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/mounts", s.handleUI(handleMountList), http.MethodGet)

	registerAppAPI(m, "/api/v1/current-user", s.handleUIPossiblyNotConnected(handleCurrentUser), http.MethodGet)
	registerAppAPI(m, "/api/v1/ui-preferences", s.handleUIPossiblyNotConnected(handleGetUIPreferences), http.MethodGet)
	registerAppAPI(m, "/api/v1/ui-preferences", s.handleUIPossiblyNotConnected(handleSetUIPreferences), http.MethodPut)

	registerAppAPI(m, "/api/v1/tasks-summary", s.handleUIPossiblyNotConnected(handleTaskSummary), http.MethodGet)
	registerAppAPI(m, "/api/v1/tasks", s.handleUIPossiblyNotConnected(handleTaskList), http.MethodGet)
	registerAppAPI(m, "/api/v1/tasks-all", s.handleUIPossiblyNotConnected(handleTaskListAll), http.MethodGet)
	registerAppAPI(m, "/api/v1/tasks/upcoming", s.handleUIPossiblyNotConnected(handleTasksUpcoming), http.MethodGet)
	registerAppAPI(m, "/api/v1/tasks/{taskID}", s.handleUIPossiblyNotConnected(handleTaskInfo), http.MethodGet)
	registerAppAPI(m, "/api/v1/tasks/{taskID}/errors", s.handleUIPossiblyNotConnected(handleTaskErrors), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/repo/storage-usage-history", s.handleUI(handleStorageUsageHistory), http.MethodGet)
	registerAppAPI(m, "/api/v1/tasks/{taskID}/logs", s.handleUIPossiblyNotConnected(handleTaskLogs), http.MethodGet)
	registerAppAPI(m, "/api/v1/tasks/{taskID}/cancel", s.handleUIPossiblyNotConnected(handleTaskCancel), http.MethodPost)

	s.registerRepoAPI(m, "/api/v1/notificationProfiles", s.handleUI(handleNotificationProfileCreate), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/notificationProfiles/{profileName}", s.handleUI(handleNotificationProfileDelete), http.MethodDelete)
	s.registerRepoAPI(m, "/api/v1/notificationProfiles/{profileName}", s.handleUI(handleNotificationProfileGet), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/notificationProfiles", s.handleUI(handleNotificationProfileList), http.MethodGet)

	s.registerRepoAPI(m, "/api/v1/testNotificationProfile", s.handleUI(handleNotificationProfileTest), http.MethodPost)
}

// SetupControlAPIHandlers registers control API handlers.
func (s *Server) SetupControlAPIHandlers(m *mux.Router) {
	// server control API, requires authentication as `server-control` and no CSRF token.
	s.registerRepoAPI(m, "/api/v1/control/sources", s.handleServerControlAPI(handleSourcesList), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/control/status", s.handleServerControlAPIPossiblyNotConnected(handleRepoStatus), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/control/flush", s.handleServerControlAPI(handleFlush), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/control/refresh", s.handleServerControlAPI(handleRefresh), http.MethodPost)
	registerAppAPI(m, "/api/v1/control/shutdown", s.handleServerControlAPIPossiblyNotConnected(handleShutdown), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/control/trigger-snapshot", s.handleServerControlAPI(handleUpload), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/control/cancel-snapshot", s.handleServerControlAPI(handleCancel), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/control/pause-source", s.handleServerControlAPI(handlePause), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/control/resume-source", s.handleServerControlAPI(handleResume), http.MethodPost)
	s.registerRepoAPI(m, "/api/v1/control/throttle", s.handleServerControlAPI(handleRepoGetThrottle), http.MethodGet)
	s.registerRepoAPI(m, "/api/v1/control/throttle", s.handleServerControlAPI(handleRepoSetThrottle), http.MethodPut)
	registerAppAPI(m, "/api/v1/control/repos", s.handleServerControlAPIPossiblyNotConnected(handleReposList), http.MethodGet)
	registerAppAPI(m, "/api/v1/control/repos", s.handleServerControlAPIPossiblyNotConnected(handleReposAdd), http.MethodPost)
	registerAppAPI(m, "/api/v1/control/repos/create", s.handleServerControlAPIPossiblyNotConnected(handleReposCreate), http.MethodPost)
	// Not registerAPI -- see the matching UI route's own comment above.
	m.HandleFunc("/api/v1/control/repos/{repoID}", s.handleServerControlAPIPossiblyNotConnected(handleReposRemove)).Methods(http.MethodDelete)
	m.HandleFunc("/api/v1/control/repos/{repoID}", s.handleServerControlAPIPossiblyNotConnected(handleReposUpdate)).Methods(http.MethodPatch)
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

	// there is no default target: a request that names none has none (and no repository)
	id := mux.Vars(r)["repoID"]

	var rep repo.Repository

	if cr := s.repos[id]; id != "" && cr != nil {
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

// defaultRefreshInterval is used whenever Options.RefreshInterval is zero or negative (every caller that
// doesn't care to set it explicitly -- e.g. most tests construct *Server directly via New(&Options{...})
// without ever setting it, unlike the CLI, which always supplies its own "4h" flag default). Without this
// floor, nextRefreshTime/nextFutureTasksTime compute to clock.Now()+0 = already due, over and over --
// "refresh" (and, since this port, the strictly more expensive tasks-future pass it triggers alongside)
// would fire in a tight loop with no real delay between iterations, spawning a new goroutine per
// iteration faster than any one of them can finish and piling up without bound. Confirmed live: exactly
// this, reproduced by a test that never set RefreshInterval and did enough per-refresh work (several real
// sources, HTTP routing) for the tight loop to actually matter instead of just being wasteful.
const defaultRefreshInterval = 4 * time.Hour

// refreshInterval is Options.RefreshInterval, floored to defaultRefreshInterval when non-positive -- see
// defaultRefreshInterval's own doc comment for why zero must never be taken literally as "refresh with no
// delay at all."
func (s *Server) refreshInterval() time.Duration {
	if s.options.RefreshInterval <= 0 {
		return defaultRefreshInterval
	}

	return s.options.RefreshInterval
}

func (s *Server) refreshAsync() {
	// prevent refresh from being runnable.
	s.nextRefreshTimeLock.Lock()
	s.nextRefreshTime = clock.Now().Add(s.refreshInterval())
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
	s.nextRefreshTime = clock.Now().Add(s.refreshInterval())
	s.nextRefreshTimeLock.Unlock()

	for _, cr := range s.repos {
		if err := cr.rep.Refresh(ctx); err != nil {
			return errors.Wrap(err, "unable to refresh repository")
		}

		if err := s.syncSourcesLocked(ctx, cr); err != nil {
			return errors.Wrap(err, "unable to sync sources")
		}
	}

	// Synchronous, not just left to the periodic tasks-future pass: a policy change (handlePolicyPut calls
	// Refresh directly) must be reflected in the next-due-time the very next read, not up to
	// futureTasksPollInterval later. See admitFutureTasksLocked's own doc comment.
	s.admitFutureTasksLocked(ctx)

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

func (s *Server) endUpload(ctx context.Context, repoID string, src snapshot.SourceInfo, mwe *notifydata.ManifestWithError) {
	s.parallelSnapshotsMutex.Lock()
	defer s.parallelSnapshotsMutex.Unlock()

	userLog(ctx).Debugf("finished uploading %v", src)

	mwe = withoutIgnoredFailures(s.rules, src.Path, mwe)

	s.currentParallelSnapshots--

	if s.pendingMultiSnapshotStatus == nil {
		s.pendingMultiSnapshotStatus = map[string]notifydata.MultiSnapshotStatus{}
	}

	st := s.pendingMultiSnapshotStatus[repoID]
	st.Snapshots = append(st.Snapshots, mwe)
	s.pendingMultiSnapshotStatus[repoID] = st

	// send one snapshot report per target when the last parallel snapshot completes.
	if s.currentParallelSnapshots == 0 {
		for id, st := range s.pendingMultiSnapshotStatus {
			go s.sendSnapshotReport(id, st)
		}

		s.pendingMultiSnapshotStatus = nil
	}

	// notify one of the waiters
	s.parallelSnapshotsChanged.Signal()
}

func (s *Server) sendSnapshotReport(repoID string, st notifydata.MultiSnapshotStatus) {
	s.serverMutex.Lock()

	var rep repo.Repository

	if cr := s.repos[repoID]; cr != nil {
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
// is the sole owner of this repo's rep/sourceManagers/mounts; verify is still a Server-scoped registry
// keyed by id (see its own doc comment), so disconnecting one id correctly leaves another connected id's
// verify alone -- only taskSched's per-repo state and verify are shared across ids; sourceManagers/mounts
// are already fully per-id via connectedRepo.
// +checklocks:s.serverMutex
func (s *Server) setRepositoryLocked(ctx context.Context, id string, rep repo.Repository) error {
	existing := s.repos[id]

	if existing != nil && existing.rep == rep {
		// nothing to do
		return nil
	}

	if existing != nil {
		// Drop this repo's queued/ready tasks before tearing anything else down, so nothing in
		// taskScheduler is left waiting to run against a connectedRepo that's about to disappear (mirrors
		// stopAllSourceManagersLocked's own per-repo teardown, just for taskSched's state).
		s.taskSched.DropRepo(id)

		s.unmountAllLocked(ctx, existing)

		// close previous source managers
		userLog(ctx).Debug("stopping all source managers")
		s.stopAllSourceManagersLocked(ctx, existing)
		userLog(ctx).Debug("stopped all source managers")

		if err := existing.rep.Close(ctx); err != nil {
			return errors.Wrap(err, "unable to close previous repository")
		}

		if v := s.verify.delete(id); v != nil {
			v.stop()
		}

		unregisterTemplateLayers(existing.rep)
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

	s.registerTemplateLayers(id, rep)

	if err := s.syncSourcesLocked(ctx, cr); err != nil {
		s.stopAllSourceManagersLocked(ctx, cr)
		unregisterTemplateLayers(rep)
		delete(s.repos, id)

		return err
	}

	if s.options.EnableVerifier {
		s.verify.set(id, startVerifier(ctx, s, id, rep))
	}

	// Synchronous, not just left to the periodic tasks-future pass -- see admitFutureTasksLocked's own doc
	// comment: a caller that connects a repo and immediately asks "what's next" must see it right away.
	s.admitFutureTasksLocked(ctx)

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

	// TODO: derived from whichever connectedRepo syncs last, which is arbitrary with more than one target
	// connected -- needs a real decision (explicit server-level config vs. min/max across targets).
	s.setMaxParallelSnapshotsLocked(userhostPol.UploadPolicy.MaxParallelSnapshots.OrDefault(1))

	for _, ss := range snapshotSources {
		sources[ss] = true
	}

	for _, pol := range policies {
		if pol.Target().Path != "" && pol.Target().Host != "" && pol.Target().UserName != "" {
			sources[pol.Target()] = true
		}
	}

	// A source deliberately unassigned from this repo with "keep snapshots" (multi-repo Stage 6) leaves
	// its manifests and policy in place, so it would otherwise show up above and be resurrected on every
	// periodic resync/reconnect. retired_sources is the explicit "do not resurrect" record for that case.
	if s.options.LocalDB != nil {
		for src := range sources {
			if retired, err := s.options.LocalDB.IsRetired(cr.id, src.String()); err == nil && retired {
				delete(sources, src)
			}
		}
	}

	// copy existing sources to a map, from which we will remove sources that are found
	// in the repository
	oldSourceManagers := maps.Clone(cr.sourceManagers)

	for src := range sources {
		// Record this (repo, source) pair as real, persistent config every time it's seen live --
		// independent of whether cr stays connected. This is also how the sources table gets backfilled
		// the first time each repo is reconnected after this table's introduction: AssignSource is a
		// no-op once the pair is already recorded. See schemaConfigSources.
		if s.options.LocalDB != nil {
			if err := s.options.LocalDB.AssignSource(cr.id, src); err != nil {
				userLog(ctx).Errorf("unable to record source assignment for %v: %v", src, err)
			}
		}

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

	// whatever is left in oldSourceManagers are managers for sources that don't exist anymore -- gone
	// from the repo's own manifests and policies, not just retired with "keep snapshots" (those were
	// already filtered out of "sources" above and so never reach here). Remove their assignment too, and
	// stop their source manager.
	for src, sm := range oldSourceManagers {
		if s.options.LocalDB != nil {
			if err := s.options.LocalDB.UnassignSource(cr.id, src); err != nil {
				userLog(ctx).Errorf("unable to remove source assignment for %v: %v", src, err)
			}
		}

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
	return strings.HasPrefix(path, "/sources") ||
		strings.HasPrefix(path, "/snapshots") ||
		strings.HasPrefix(path, "/policies") ||
		strings.HasPrefix(path, "/tasks") ||
		strings.HasPrefix(path, "/preferences") ||
		strings.HasPrefix(path, "/restore") ||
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
	// ConfigFile is the repository config the server was started with. It is only where a first target is
	// seeded from and where new targets' config files are placed beside -- no request ever defaults to it.
	ConfigFile string
	// RepositoryServerRepoID is the target that repository clients (kopia repo connect server) are served from.
	// Empty: the server accepts no repository clients.
	RepositoryServerRepoID   string
	ConnectOptions           *repo.ConnectOptions
	RefreshInterval          time.Duration
	MaxConcurrency           int
	Authenticator            auth.Authenticator
	Authorizer               auth.Authorizer
	PasswordPersist          passwordpersist.Strategy
	AuthCookieSigningKey     string
	LogRequests              bool
	UIUser                   string // name of the user allowed to access the UI API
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
	// TaskHistoryBackupFile, when set, receives a consistent copy of the operations database regularly.
	TaskHistoryBackupFile string
	// ConfigBackupFile, when set, receives a consistent copy of the config database regularly -- the repo
	// registry and source assignments change far less often than task history, but losing them is worse.
	ConfigBackupFile string
	// LocalDB is the server's local SQLite database -- the multi-repo registry, and (local_state table) UI
	// preferences and the verifier's own persisted state. Always set by the CLI regardless of --task-history,
	// since the registry and these small blobs are load-bearing (the startup loop and the /api/v1/repos and
	// /api/v1/ui-preferences endpoints all need them), unlike task history recording itself. Deliberately a
	// separate field from TaskHistory, even though both are backed by the same underlying *taskstore.Store
	// today: TaskHistory being nil must keep meaning "don't record", never "there is no local database."
	LocalDB *taskstore.Store
	// LocalStateDir holds the few remaining small JSON files a server keeps locally and that are each owned
	// by their own package's file-based persistence (notification destinations, exclusion rules, ignored
	// errors) rather than simple blobs internal/server can put straight into LocalDB's local_state table.
	LocalStateDir string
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
// is no repository configured. retriesIndefinitely must be true when initializer is (or wraps)
// RetryInitRepository: such an initializer only ever gives up when ctx itself is canceled, so the task
// runs via RunRetryingIndefinitely instead of Run, keeping the generic storage-stall watchdog from
// mistaking that deliberate, unbounded retry loop for a stuck task and killing it after stallTimeout()
// -- which would otherwise leave id disconnected until the whole server process restarts.
func (s *Server) InitRepositoryAsync(ctx context.Context, id, mode string, initializer InitRepositoryFunc, wait, retriesIndefinitely bool) (string, error) {
	var wg sync.WaitGroup

	var taskID string

	wg.Add(1)

	run := s.taskmgr.Run
	if retriesIndefinitely {
		run = s.taskmgr.RunRetryingIndefinitely
	}

	//nolint:errcheck
	go run(ctx, id, "Repository", mode, func(ctx context.Context, ctrl uitask.Controller) error {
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

	defer s.endUpload(ctx, id, src, &result)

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
		notifyhub.Event{ID: notifyhub.EventFailed, RepoID: id, TargetName: s.repoDisplayName(id), Source: src.Path},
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
	s.recordUnchangedCheck(ctx, id, src, &result)

	// nothing changed, so nothing was saved (result.Manifest.ID is empty) -- a sample/full AfterSnapshotVerify
	// still has real, existing data worth re-checking, so verify the previous (unchanged) snapshot instead;
	// AfterSnapshotVerifyNew re-checks it only until its data has been read back once (see verifyNewData).
	verifyManifest := &result.Manifest
	if err == nil && !result.Saved && result.Previous != nil {
		verifyManifest = result.Previous
	}

	s.verifyNewData(ctx, id, rep, verifyManifest, result.Saved, err)

	if err == nil {
		var failedCount, totalFiles int64

		if rs := result.Manifest.RootEntry; rs != nil && rs.DirSummary != nil {
			failedCount, totalFiles = int64(failedFiles(&result.Manifest, s.rules)), rs.DirSummary.TotalFileCount
		}

		s.emitSnapshotSuccess(ctx, id, src.Path, failedCount, totalFiles, clock.Now().Sub(started))
	}

	return err
}

func (s *Server) runMaintenanceTask(ctx context.Context, id string, dr repo.DirectRepository, willExhaustRetriesOnFailure bool) error {
	// maintenanceCycleLabel predicts which cycle ModeAuto is about to resolve to, so the task can be labeled
	// up front -- the real decision only happens deep inside maintenance.RunExclusive (unexported shouldRun),
	// by which point the task's description is already fixed and there's no API to change it afterward. A
	// schedule change racing this read could make the label stale, but it never affects which cycle actually
	// runs -- ModeAuto still resolves for real, independently, inside RunExclusive below.
	description := "Periodic maintenance (" + maintenanceCycleLabel(ctx, dr) + ")"
	started := clock.Now()

	// a sleeping Mac drops the NAS connection and the maintenance run stalls for the whole nap -- the same
	// failure mode runSnapshotVerify already guards against. executeScheduledTask owns keeping the Mac awake
	// for this, same as it does for Snapshot/Verify. Maintenance now participates in the same
	// classify/TakeRetry tiers as Snapshot/Verify (task_scheduler.go) instead of having no retry tier at
	// all, so willExhaustRetriesOnFailure is no longer always true.
	err := s.executeScheduledTask(ctx, func() {}, willExhaustRetriesOnFailure,
		func(ctx context.Context) error {
			return s.taskmgr.Run(ctx, id, "Maintenance", description, func(ctx context.Context, ctrl uitask.Controller) error {
				return runCancelable(ctx, ctrl, func(ctx context.Context) error {
					runErr := repo.DirectWriteSession(ctx, dr, repo.WriteSessionOptions{
						Purpose: "periodicMaintenance",
					}, func(ctx context.Context, w repo.DirectRepositoryWriter) error {
						// rewriting packs reads each piece of file data once, then deletes the pack it came from: a copy
						// in the cache would only fill the disk. The garbage-collection walk over every folder is what the
						// folder-listing cache is for, so that stays.
						return snapshotmaintenance.Run(cache.WithBypassFileData(ctx), w, maintenance.ModeAuto, false, maintenance.SafetyFull)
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

	// Independent of the notifyhub.Event emit above -- this is notifyHub's own notification-destinations
	// system; "generic-error" is a repo-stored notification profile delivery (Pushover/webhook/etc.) that
	// Snapshot/Verify's per-task failures have no equivalent of at all. Carried over unchanged from the old
	// srvMaintenance goroutine's own call, same gating, just relocated here now that goroutine is gone.
	if err != nil && s.enableErrorNotifications() && !s.justWokeFromSleep() {
		notification.Send(ctx, dr, "generic-error",
			notifydata.NewErrorInfo("Maintenance", "Scheduled Maintenance", started, clock.Now(), err),
			notification.SeverityError, s.notificationTemplateOptions())
	}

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
// their caller resolved (see requestContext.repoID).
func (s *Server) getOrCreateSourceManager(ctx context.Context, id string, src snapshot.SourceInfo) *sourceManager {
	s.serverMutex.Lock()
	defer s.serverMutex.Unlock()

	cr := s.repos[id]

	if cr.sourceManagers[src] == nil {
		// an explicit call here is always an intentional assign (New Source, or re-adding a repo to an
		// existing source), so a previous "keep snapshots" retirement no longer applies.
		if s.options.LocalDB != nil {
			if err := s.options.LocalDB.Unretire(id, src.String()); err != nil {
				userLog(ctx).Warnf("unable to clear retired flag for %v in %v: %v", src, id, err)
			}
		}

		userLog(ctx).Debugf("creating source manager for %v", src)
		sm := newSourceManager(src, s, cr.id, cr.rep)
		cr.sourceManagers[src] = sm

		sm.start(ctx, s.isLocal(src, cr))

		// Synchronous, not just left to the periodic tasks-future pass -- see admitFutureTasksLocked's own
		// doc comment: a caller that creates a source and immediately asks "what's next" (handleSourcesCreate,
		// the upcoming-tasks API) must see it right away, not up to futureTasksPollInterval later.
		s.admitFutureTasksLocked(ctx)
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

// getSchedulerItems is internal/scheduler's GetItemsFunc: exactly two items now, "refresh" (unchanged --
// re-syncs sources/policies on its own, much coarser RefreshInterval) and "tasks", wrapping
// taskScheduler's own single earliest-queue-time/ExecuteTask pair -- replacing the old per-source
// snapshot/verify items and the per-repo maintenance item, all of which now flow through taskScheduler's
// one queue instead.
func (s *Server) getSchedulerItems(ctx context.Context, now time.Time) []scheduler.Item {
	s.nextRefreshTimeLock.Lock()
	nrt := s.nextRefreshTime
	s.nextRefreshTimeLock.Unlock()

	s.nextFutureTasksTimeLock.Lock()
	nftt := s.nextFutureTasksTime
	s.nextFutureTasksTimeLock.Unlock()

	result := []scheduler.Item{
		{Description: "refresh", Trigger: s.refreshAsync, NextTime: nrt},
		{Description: "tasks-future", Trigger: s.runFutureTasksPass, NextTime: nftt},
	}

	if nextTaskTime, ok := s.taskSched.EarliestQueueTime(); ok {
		result = append(result, scheduler.Item{Description: "tasks", Trigger: s.taskSched.ExecuteTask, NextTime: nextTaskTime})
	}

	return result
}

func (s *Server) refreshScheduler(reason string) {
	select {
	case s.schedulerRefresh <- reason:
	default:
	}
}

// futureTasksPollInterval is how often runFutureTasksPass recomputes and admits every source's/repo's
// natural due time into taskScheduler. Deliberately independent of, and much shorter than, the "refresh"
// item's own RefreshInterval (default 4h, far too coarse to be the only thing that ever proposes new
// work) -- both still flow through the one existing internal/scheduler.Scheduler instance via
// getSchedulerItems, so this is not a second timer in the sense scheduler-design.md's invariant means:
// taskScheduler itself still owns none.
const futureTasksPollInterval = 2 * time.Minute

// runFutureTasksPass is "tasks-future"'s own scheduler.Item Trigger: a lightweight, read-locked pass that
// builds every local source's and every connected repo's taskScheduler.GetFutureTasks input and admits
// whatever's naturally due. Re-arms itself to run again in futureTasksPollInterval.
func (s *Server) runFutureTasksPass() {
	s.nextFutureTasksTimeLock.Lock()
	s.nextFutureTasksTime = clock.Now().Add(futureTasksPollInterval)
	s.nextFutureTasksTimeLock.Unlock()

	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	s.admitFutureTasksLocked(s.rootctx)
}

// admitFutureTasksLocked is runFutureTasksPass's body, factored out so refreshLocked and
// setRepositoryLocked's connect path -- both already holding serverMutex as writer -- can call it
// synchronously too, instead of waiting out futureTasksPollInterval. Without this, a caller that connects
// a repo, adds a source, or changes a policy and then immediately asks "what's next" (Status(), the
// upcoming-tasks API, a test) would race the periodic pass and see nothing admitted yet -- the old
// findClosestNext*TimeReadLocked computed fresh on every single read, with no polling delay at all, so
// this synchronous call at every state-changing site is what keeps that same no-delay guarantee instead of
// trading it away for the periodic pass's simplicity.
// +checklocksread:s.serverMutex
func (s *Server) admitFutureTasksLocked(ctx context.Context) {
	var sources []futureSourceInput

	var maints []futureMaintenanceInput

	for _, cr := range s.repos {
		sources = append(sources, s.futureSourceInputsLocked(cr)...)

		if m, ok := s.maintenanceInputFor(ctx, cr); ok {
			maints = append(maints, m)
		}
	}

	s.taskSched.GetFutureTasks(ctx, clock.Now(), s.retryTierSettings(), sources, maints)
}

// futureSourceInputsLocked builds cr's local sources' futureSourceInput slice. +checklocksread:s.serverMutex
func (s *Server) futureSourceInputsLocked(cr *connectedRepo) []futureSourceInput {
	var out []futureSourceInput

	for _, sm := range cr.sourceManagers {
		if !s.isLocal(sm.src, cr) {
			continue
		}

		s.seedSchedulerHistory(cr.id, sm)

		pol, verifyPol, paused := sm.schedulingInputs()
		lastVerification, hasVerification := s.lastVerificationTime(cr.id, sm.src, verifyPol.EffectiveMode())

		out = append(out, futureSourceInput{
			repo: cr.id, source: sm.src.String(),
			paused:               paused,
			pol:                  pol,
			verifyPol:            verifyPol,
			lastVerificationTime: lastVerification,
			hasVerification:      hasVerification,
		})
	}

	return out
}

// seedSchedulerHistory tells taskScheduler about sm's snapshots from before this process started: the newest
// complete one (which a follow-up Verify targets) and the last finished attempt, whether or not it saved. Both
// merge newest-wins, so a run this process made itself is never overwritten.
func (s *Server) seedSchedulerHistory(repoID string, sm *sourceManager) {
	lastRun, complete := sm.knownHistory()

	key := cadenceKey{repo: repoID, source: sm.src.String(), typ: TaskSnapshot}

	if complete != nil {
		s.taskSched.NoteExternalCompletion(key, completionInfo{at: complete.EndTime.ToTime(), manifest: complete})

		if end := complete.EndTime.ToTime(); end.After(lastRun) {
			lastRun = end
		}
	}

	if !lastRun.IsZero() {
		s.taskSched.NoteExternalAttempt(key, lastRun)
	}
}

// maintenanceInputFor builds cr's futureMaintenanceInput, or ok=false when maintenance isn't eligible on
// this repo connection -- not a DirectRepository, or read-only, the same eligibility
// maybeStartMaintenanceManager used to check once at connect time, now checked fresh on every admission
// pass instead (cheap; a connection's directness/read-only-ness doesn't change without a reconnect).
func (s *Server) maintenanceInputFor(ctx context.Context, cr *connectedRepo) (futureMaintenanceInput, bool) {
	dr, ok := cr.rep.(repo.DirectRepository)
	if !ok || cr.rep.ClientOptions().ReadOnly {
		return futureMaintenanceInput{}, false
	}

	return futureMaintenanceInput{
		repo:                   cr.id,
		minMaintenanceInterval: s.options.MinMaintenanceInterval,
		nextTime: func(ctx context.Context) (time.Time, error) {
			return maintenance.TimeToAttemptNextMaintenance(ctx, dr)
		},
		periodEstimate: func() (time.Duration, bool) {
			mp, err := maintenance.GetParams(ctx, dr)
			if err != nil {
				return 0, false
			}

			if mp.QuickCycle.Enabled {
				return mp.QuickCycle.Interval, true
			}

			if mp.FullCycle.Enabled {
				return mp.FullCycle.Interval, true
			}

			return 0, false
		},
	}, true
}

// sourceManagerFor resolves repoID+source (SourceInfo.String() form) to its sourceManager.
// +checklocksread:s.serverMutex
func (s *Server) sourceManagerFor(repoID, source string) (*sourceManager, bool) {
	cr := s.repos[repoID]
	if cr == nil {
		return nil, false
	}

	for _, sm := range cr.sourceManagers {
		if sm.src.String() == source {
			return sm, true
		}
	}

	return nil, false
}

func (s *Server) lookupSourceManager(repoID, source string) (*sourceManager, bool) {
	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	return s.sourceManagerFor(repoID, source)
}

// nextTaskTime implements sourceManagerServerInterface for Status()'s display.
func (s *Server) nextTaskTime(repo, source string, typ TaskType) (time.Time, bool) {
	return s.taskSched.NextTaskTime(repo, source, typ)
}

// requestManualSnapshot implements sourceManagerServerInterface's UI-triggered "Snapshot now" path.
func (s *Server) requestManualSnapshot(id string, src snapshot.SourceInfo, paused bool) {
	s.taskSched.RequestManual(id, src.String(), TaskSnapshot, nil, paused, s.retryTierSettings())
}

// requestManualMaintenance nudges maintenance to run for id now instead of waiting for its next scheduled
// cycle -- used right after an action that just orphaned content (deleteSourceDataAndPolicy's manifest
// deletion) so the freed space is reclaimed sooner. This does not make that content immediately
// reclaimable: maintenance's own minimum-age safety margin (maintenance.SafetyFull) still applies, so
// content orphaned by this very call stays "too recent to delete" until a later cycle regardless -- this
// only avoids also waiting out the normal schedule interval on top of that. Source is the repo id itself,
// matching every other TaskMaintenance Task (see onTaskFinished's own doc comment).
func (s *Server) requestManualMaintenance(id string) {
	s.taskSched.RequestManual(id, id, TaskMaintenance, nil, false, s.retryTierSettings())
}

// onTaskFinished implements taskSchedulerDeps.onTaskFinished: narrowly re-admits just this one
// repo+source+type's natural next occurrence immediately after Execute finishes, instead of waiting out
// the periodic tasks-future pass -- see that field's own doc comment in task_scheduler.go for why a
// recurring schedule needs this. For TaskMaintenance, source is the repo id itself (matching how
// naturalMaintenanceTask builds the Task); for Snapshot/Verify it resolves the real sourceManager and
// reuses the exact same input-building GetFutureTasks already does for the periodic pass, just scoped to
// one source instead of every connected repo's.
func (s *Server) onTaskFinished(repo, source string, typ TaskType) {
	if typ == TaskMaintenance {
		s.serverMutex.RLock()
		cr := s.repos[repo]
		s.serverMutex.RUnlock()

		if cr == nil {
			return
		}

		if m, ok := s.maintenanceInputFor(s.rootctx, cr); ok {
			s.taskSched.GetFutureTasks(s.rootctx, clock.Now(), s.retryTierSettings(), nil, []futureMaintenanceInput{m})
		}

		return
	}

	sm, ok := s.lookupSourceManager(repo, source)
	if !ok {
		return
	}

	// The old runAttempt called this unconditionally after every Snapshot/Verify attempt -- success,
	// failure, scheduled or manual -- and losing it in the port left sm's own cached display/verify state
	// (lastSnapshot, lastCompleteSnapshot, manifestsSinceLastCompleteSnapshot) stale until the next
	// coarse "refresh" pass (RefreshInterval, 4h default): a real, just-completed Snapshot wouldn't show
	// up in /api/v1/sources, and verifyInputs() would hand runTask's TaskVerify dispatch an old manifest
	// instead of the one GetFutureTasks actually admitted the Verify for. Cheap (one ListSnapshots call),
	// same cost the old code already paid here.
	sm.refreshStatus(s.rootctx)

	pol, verifyPol, paused := sm.schedulingInputs()
	lastVerification, hasVerification := s.lastVerificationTime(repo, sm.src, verifyPol.EffectiveMode())

	src := futureSourceInput{
		repo: repo, source: source,
		paused:               paused,
		pol:                  pol,
		verifyPol:            verifyPol,
		lastVerificationTime: lastVerification,
		hasVerification:      hasVerification,
	}

	s.taskSched.GetFutureTasks(s.rootctx, clock.Now(), s.retryTierSettings(), []futureSourceInput{src}, nil)
}

// runTask is taskScheduler's injected run dependency: the real dispatch from a Task to the existing,
// unchanged attempt logic (runSnapshotTask/runVerifyTask/runMaintenanceTask), resolving whatever the Task
// doesn't carry itself (the sourceManager, its repo.Repository, a fresh read of current policy/last-
// complete-snapshot) at execution time, the same way getOrCreateSourceManager resolves a connectedRepo by
// id.
func (s *Server) runTask(ctx context.Context, t Task) (*snapshot.Manifest, error) {
	willExhaust := t.WouldExhaustOnFailure()

	switch t.Type {
	case TaskSnapshot:
		sm, ok := s.lookupSourceManager(t.Repo, t.Source)
		if !ok {
			return nil, errors.Errorf("source %q not found in repo %q", t.Source, t.Repo)
		}

		var result notifydata.ManifestWithError

		err := s.runSnapshotTask(ctx, t.Repo, sm.src, sm.rep, willExhaust, func(ctx context.Context, ctrl uitask.Controller, r *notifydata.ManifestWithError) error {
			innerErr := sm.snapshotInternal(ctx, ctrl, r)
			result = *r

			return innerErr
		})

		sm.setStatus("IDLE")

		if err == nil {
			sm.setLastRunAt(clock.Now(), result.Manifest.ID == "")
		}

		if err != nil || result.Manifest.ID == "" {
			return nil, err
		}

		return &result.Manifest, nil

	case TaskVerify:
		sm, ok := s.lookupSourceManager(t.Repo, t.Source)
		if !ok {
			return nil, errors.Errorf("source %q not found in repo %q", t.Source, t.Repo)
		}

		m, mode, percent, ok := sm.verifyInputs()
		if !ok {
			return nil, errors.New("nothing to verify yet")
		}

		return nil, s.runVerifyTask(ctx, t.Repo, sm.rep, m, mode, percent, sm.src.Path, willExhaust, func() {})

	case TaskMaintenance:
		s.serverMutex.RLock()
		cr := s.repos[t.Repo]
		s.serverMutex.RUnlock()

		if cr == nil {
			return nil, errors.Errorf("repo %q not connected", t.Repo)
		}

		dr, ok := cr.rep.(repo.DirectRepository)
		if !ok || cr.rep.ClientOptions().ReadOnly {
			return nil, errors.New("maintenance is not eligible on this repository connection")
		}

		return nil, s.runMaintenanceTask(ctx, t.Repo, dr, willExhaust)

	default:
		return nil, errors.Errorf("unknown task type %v", t.Type)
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
		nextRefreshTime:      clock.Now().Add(max(options.RefreshInterval, defaultRefreshInterval)), // see refreshInterval's doc comment
		nextFutureTasksTime:  clock.Now(),
		schedulerRefresh:     make(chan string, 1),
	}

	s.taskmgr.StallTimeout = s.storageStallTimeout

	s.taskSched = newTaskScheduler(context.WithoutCancel(ctx), taskSchedulerDeps{
		pokeTimer:            func() { s.refreshScheduler("task admitted") },
		run:                  s.runTask,
		verifyNewDataEnabled: func(string, string) bool { return false }, // AfterSnapshotVerify already handles this, via verifyNewData's own quiet, non-alerting path -- see Execute's follow-up-verify doc comment
		classifyTask:         func(t *Task) { classify(t, s.retryTierSettings(), func() (time.Duration, bool) { return 0, false }) },
		stableDeferralReason: s.stableDeferralReason,
		deferralReason:       s.deferralReason,
		onTaskFinished:       s.onTaskFinished,
	})

	s.parallelSnapshotsChanged = sync.NewCond(&s.parallelSnapshotsMutex)

	s.setupRules(ctx)
	s.setupNotifications(ctx)

	// mounts do not survive a restart, so file data left in a cache from before it has no one to serve
	s.clearFileDataCaches(ctx, "")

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
	s.taskSched.Stop()

	return nil
}
