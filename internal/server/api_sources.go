package server

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/ospath"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

func handleSourcesList(_ context.Context, rc requestContext) (any, *apiError) {
	_, multiUser := rc.rep.(repo.DirectRepository)

	resp := &serverapi.SourcesResponse{
		Sources:       []*serverapi.SourceStatus{},
		LocalHost:     rc.rep.ClientOptions().Hostname,
		LocalUsername: rc.rep.ClientOptions().Username,
		MultiUser:     multiUser,
	}

	failuresBySource := map[string]taskstore.TaskFailure{}

	if srv, ok := rc.srv.(*Server); ok {
		if failures, available := recentTaskFailuresForRepo(srv.options.TaskHistory, rc.repoID); available {
			for _, f := range failures {
				failuresBySource[f.Source] = f
			}
		}
	}

	for src, v := range rc.srv.snapshotAllSourceManagers(rc.repoID) {
		if sourceMatchesURLFilter(src, rc.req.URL.Query()) {
			st := v.Status()
			lastRun, lastRunUnchanged := v.lastRun()
			st.Overdue = sourceOverdue(st, lastRun, clock.Now())

			if !lastRun.IsZero() {
				st.LastRun = &lastRun
				st.LastRunUnchanged = lastRunUnchanged
			}

			if f, ok := failuresBySource[src.String()]; ok {
				st.LastAttemptFailed = true
				st.LastAttemptError = taskFailureReason(f)
			}

			markSourceIgnoredFailures(rc, st)
			resp.Sources = append(resp.Sources, st)
		}
	}

	sort.Slice(resp.Sources, func(i, j int) bool {
		return resp.Sources[i].Source.String() < resp.Sources[j].Source.String()
	})

	return resp, nil
}

func handleSourcesCreate(ctx context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.CreateSnapshotSourceRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	if req.Path == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, "missing path")
	}

	if req.Policy == nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "missing policy")
	}

	req.Path = ospath.ResolveUserFriendlyPath(req.Path, true)

	_, err := os.Stat(req.Path)
	if os.IsNotExist(err) {
		return nil, requestError(serverapi.ErrorPathNotFound, "path does not exist")
	}

	if err != nil {
		return nil, internalServerError(err)
	}

	sourceInfo := snapshot.SourceInfo{
		UserName: rc.rep.ClientOptions().Username,
		Host:     rc.rep.ClientOptions().Hostname,
		Path:     req.Path,
	}

	resp := &serverapi.CreateSnapshotSourceResponse{}

	if err = repo.WriteSession(ctx, rc.rep, repo.WriteSessionOptions{
		Purpose: "handleSourcesCreate",
	}, func(ctx context.Context, w repo.RepositoryWriter) error {
		return policy.SetPolicy(ctx, w, sourceInfo, req.Policy)
	}); err != nil {
		return nil, internalServerError(errors.Wrap(err, "unable to set initial policy"))
	}

	if srv, ok := rc.srv.(*Server); ok && srv.options.LocalDB != nil {
		if err := srv.options.LocalDB.AssignSource(rc.repoID, sourceInfo); err != nil {
			return nil, internalServerError(err)
		}

		if err := srv.options.LocalDB.RememberSource(sourceInfo); err != nil {
			return nil, internalServerError(err)
		}
	}

	manager := rc.srv.getOrCreateSourceManager(ctx, rc.repoID, sourceInfo)

	if req.CreateSnapshot {
		resp.SnapshotStarted = true

		userLog(ctx).Debugf("scheduling snapshot of %v immediately...", sourceInfo)
		manager.scheduleSnapshotNow()
	}

	return resp, nil
}

// handleSourcesRemember records a folder as a source of its own, with no target yet. A target is added to it
// afterwards the same way as to any source. Remembering a known source again changes nothing.
func handleSourcesRemember(_ context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.CreateSnapshotSourceRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	if req.Path == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, "missing path")
	}

	req.Path = ospath.ResolveUserFriendlyPath(req.Path, true)

	if _, err := os.Stat(req.Path); os.IsNotExist(err) {
		return nil, requestError(serverapi.ErrorPathNotFound, "path does not exist")
	} else if err != nil {
		return nil, internalServerError(err)
	}

	srv, ok := rc.srv.(*Server)
	if !ok || srv.options.LocalDB == nil {
		return nil, internalServerError(errors.New("no local database configured"))
	}

	sourceInfo := snapshot.SourceInfo{
		UserName: rc.rep.ClientOptions().Username,
		Host:     rc.rep.ClientOptions().Hostname,
		Path:     req.Path,
	}

	if err := srv.options.LocalDB.RememberSource(sourceInfo); err != nil {
		return nil, internalServerError(err)
	}

	return &serverapi.Empty{}, nil
}

// buildSourceStatuses is handleSourcesList's own per-source loop, factored out so handleSourcesAllList
// can build the same shape for every connected repo instead of duplicating this logic.
func buildSourceStatuses(rc requestContext, id string, cr *connectedRepo) []*serverapi.SourceStatus {
	out := []*serverapi.SourceStatus{}

	failuresBySource := map[string]taskstore.TaskFailure{}

	if srv, ok := rc.srv.(*Server); ok {
		if failures, available := recentTaskFailuresForRepo(srv.options.TaskHistory, id); available {
			for _, f := range failures {
				failuresBySource[f.Source] = f
			}
		}
	}

	for src, v := range cr.sourceManagers {
		if !sourceMatchesURLFilter(src, rc.req.URL.Query()) {
			continue
		}

		st := v.Status()
		lastRun, lastRunUnchanged := v.lastRun()
		st.Overdue = sourceOverdue(st, lastRun, clock.Now())

		if !lastRun.IsZero() {
			st.LastRun = &lastRun
			st.LastRunUnchanged = lastRunUnchanged
		}

		if f, ok := failuresBySource[src.String()]; ok {
			st.LastAttemptFailed = true
			st.LastAttemptError = taskFailureReason(f)
		}

		markSourceIgnoredFailures(rc, st)
		out = append(out, st)
	}

	return out
}

// handleSourcesUnassign removes a source from this one repo (multi-repo Stage 6). KeepSnapshots stops
// scheduling it here while leaving its manifests and policy (and their retention) in place, recording a
// retired_sources row so syncSourcesLocked does not resurrect it; otherwise every manifest and the
// policy are deleted outright, same as DeleteSnapshotsRequest.DeleteSourceAndPolicy.
func handleSourcesUnassign(ctx context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.UnassignSourceRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request")
	}

	if !req.KeepSnapshots {
		if apiErr := deleteSourceDataAndPolicy(ctx, rc, req.Source); apiErr != nil {
			return nil, apiErr
		}

		return &serverapi.Empty{}, nil
	}

	if !rc.srv.deleteSourceManager(ctx, rc.repoID, req.Source) {
		return nil, requestError(serverapi.ErrorNotFound, "unknown source")
	}

	if srv, ok := rc.srv.(*Server); ok {
		if err := srv.forgetGenerated(req.Source, rc.repoID); err != nil {
			return nil, internalServerError(err)
		}
	}

	if srv, ok := rc.srv.(*Server); ok && srv.options.LocalDB != nil {
		if err := srv.options.LocalDB.Retire(rc.repoID, req.Source.String()); err != nil {
			return nil, internalServerError(err)
		}

		if err := srv.options.LocalDB.UnassignSource(rc.repoID, req.Source); err != nil {
			return nil, internalServerError(err)
		}

		if err := srv.options.LocalDB.DeleteCachedSource(rc.repoID, req.Source.String()); err != nil {
			return nil, internalServerError(err)
		}
	}

	return &serverapi.Empty{}, nil
}

// handleSourcesForget deletes a source's own record entirely (see schemaConfigKnownSources) -- the
// "delete source" action, distinct from handleSourcesUnassign which only ever touches one repo and never
// removes the source itself. Repo-agnostic: it does not require, or even look at, a connected repo. The
// GUI is expected to have already unassigned the source from every repo it cared to keep or delete data
// on before calling this; it's safe to call even when the source already has zero targets.
func handleSourcesForget(_ context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.ForgetSourceRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request")
	}

	srv, ok := rc.srv.(*Server)
	if !ok || srv.options.LocalDB == nil {
		return nil, internalServerError(errors.New("no local database configured"))
	}

	if err := srv.options.LocalDB.ForgetSource(req.Source); err != nil {
		return nil, internalServerError(err)
	}

	return &serverapi.Empty{}, nil
}

// repoSourceKey identifies one (repo, source) pair -- the same granularity as the sources table and the
// source_status_cache table, used below to look up a connected repo's live status for one specific
// assignment without re-scanning its whole sourceManagers map per assignment.
type repoSourceKey struct {
	repoID string
	source string
}

// handleSourcesAllList lists every source assigned to any repo (multi-repo Stage 6) -- repo-agnostic,
// like handleReposList, since it is explicitly about every repo at once. The authoritative list of what
// exists is LocalDB's sources table (AllAssignments), not which repos happen to be connected right now:
// a source assigned only to a disconnected repo must still show up, with its last-cached status and
// Disconnected set, rather than vanishing -- see schemaConfigSources.
func handleSourcesAllList(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, internalServerError(errors.New("not a *Server"))
	}

	// The real server always has a LocalDB (cli/command_server_start.go wires one up unconditionally);
	// only some lower-level unit tests construct a *Server without one, and they don't call this handler.
	if srv.options.LocalDB == nil {
		return nil, internalServerError(errors.New("no local database configured"))
	}

	displayNames := map[string]string{}

	entries, err := srv.options.LocalDB.Repos()
	if err != nil {
		return nil, internalServerError(err)
	}

	for _, e := range entries {
		displayNames[e.ID] = e.DisplayName
	}

	liveStatus := map[repoSourceKey]*serverapi.SourceStatus{}

	srv.serverMutex.RLock()

	var localHost, localUsername string

	multiUser := false

	for id, cr := range srv.repos {
		if _, isDirect := cr.rep.(repo.DirectRepository); isDirect {
			multiUser = true
		}

		if localHost == "" {
			localHost = cr.rep.ClientOptions().Hostname
			localUsername = cr.rep.ClientOptions().Username
		}

		for _, st := range buildSourceStatuses(rc, id, cr) {
			liveStatus[repoSourceKey{id, st.Source.String()}] = st

			if b, err := json.Marshal(st); err != nil {
				userLog(ctx).Errorf("unable to marshal source status for %v on %v: %v", st.Source, id, err)
			} else if err := srv.options.LocalDB.SaveSourceStatus(id, st.Source.String(), b); err != nil {
				userLog(ctx).Errorf("unable to cache source status for %v on %v: %v", st.Source, id, err)
			}
		}
	}

	srv.serverMutex.RUnlock()

	resp := &serverapi.AllSourcesResponse{
		LocalHost:     localHost,
		LocalUsername: localUsername,
		MultiUser:     multiUser,
		Sources:       []*serverapi.SourceGroup{},
	}

	groups := map[snapshot.SourceInfo]*serverapi.SourceGroup{}

	groupFor := func(src snapshot.SourceInfo) *serverapi.SourceGroup {
		g := groups[src]
		if g == nil {
			g = &serverapi.SourceGroup{Source: src, Repos: []*serverapi.RepoSourceStatus{}}
			groups[src] = g
		}

		return g
	}

	assignments, err := srv.options.LocalDB.AllAssignments()
	if err != nil {
		return nil, internalServerError(err)
	}

	cachedByRepo := map[string]map[string]json.RawMessage{}

	for _, a := range assignments {
		if !sourceMatchesURLFilter(a.Source, rc.req.URL.Query()) {
			continue
		}

		rs := &serverapi.RepoSourceStatus{RepoID: a.RepoID, DisplayName: displayNames[a.RepoID]}

		if st, ok := liveStatus[repoSourceKey{a.RepoID, a.Source.String()}]; ok {
			rs.Status = st
		} else {
			rs.Disconnected = true

			cached, ok := cachedByRepo[a.RepoID]
			if !ok {
				cached, err = srv.options.LocalDB.CachedSourcesForRepo(a.RepoID)
				if err != nil {
					return nil, internalServerError(err)
				}

				cachedByRepo[a.RepoID] = cached
			}

			if raw, ok := cached[a.Source.String()]; ok {
				var st serverapi.SourceStatus
				if err := json.Unmarshal(raw, &st); err != nil {
					userLog(ctx).Errorf("unable to parse cached source status for %v on %v: %v", a.Source, a.RepoID, err)
				} else {
					rs.Status = &st
				}
			}
		}

		groupFor(a.Source).Repos = append(groupFor(a.Source).Repos, rs)
	}

	// A source can be remembered with no assignments at all (every target removed, or none ever added) --
	// it must still show up, with an empty Repos list, rather than vanishing because it has no assignment
	// rows to iterate. See schemaConfigKnownSources.
	known, err := srv.options.LocalDB.KnownSources()
	if err != nil {
		return nil, internalServerError(err)
	}

	for _, src := range known {
		if sourceMatchesURLFilter(src, rc.req.URL.Query()) {
			groupFor(src)
		}
	}

	for _, g := range groups {
		resp.Sources = append(resp.Sources, g)
	}

	sort.Slice(resp.Sources, func(i, j int) bool {
		return resp.Sources[i].Source.String() < resp.Sources[j].Source.String()
	})

	return resp, nil
}

// markSourceIgnoredFailures applies the ignore rules to the failed files of the source's newest snapshot, on a
// copy, as the snapshot list does.
func markSourceIgnoredFailures(rc requestContext, st *serverapi.SourceStatus) {
	srv, ok := rc.srv.(*Server)
	if !ok || st.LastSnapshot == nil || st.LastSnapshot.RootEntry == nil {
		return
	}

	sum := withIgnoredFailures(srv.rules, st.Source.Path, st.LastSnapshot.RootEntry.DirSummary)
	if sum == st.LastSnapshot.RootEntry.DirSummary {
		return
	}

	m := *st.LastSnapshot
	re := *m.RootEntry
	re.DirSummary = sum
	m.RootEntry = &re
	st.LastSnapshot = &m
}

// sourceOverdue says whether the source is older than its schedule allows. It uses the same limit, and the
// same last-run fallback for a successful IgnoreIdenticalSnapshots skip, as the backup health check's own
// checkFreshness, so the two always agree -- lastRun is the sourceManager's own lastRun(), separate from
// st.LastSnapshot because a skipped-as-unchanged run never saves a new manifest.
func sourceOverdue(st *serverapi.SourceStatus, lastRun, now time.Time) bool {
	if st.Status == "PAUSED" || st.LastSnapshot == nil {
		return false
	}

	basis := st.LastSnapshot.StartTime.ToTime()
	if lastRun.After(basis) {
		basis = lastRun
	}

	return now.Sub(basis) > freshnessLimit(st.SchedulingPolicy)
}
