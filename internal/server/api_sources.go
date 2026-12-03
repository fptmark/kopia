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

	for src, v := range rc.srv.snapshotAllSourceManagers(rc.repoID) {
		if sourceMatchesURLFilter(src, rc.req.URL.Query()) {
			st := v.Status()
			lastRun, lastRunUnchanged := v.lastRun()
			st.Overdue = sourceOverdue(st, lastRun, clock.Now())

			if !lastRun.IsZero() {
				st.LastRun = &lastRun
				st.LastRunUnchanged = lastRunUnchanged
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

	manager := rc.srv.getOrCreateSourceManager(ctx, rc.repoID, sourceInfo)

	if req.CreateSnapshot {
		resp.SnapshotStarted = true

		userLog(ctx).Debugf("scheduling snapshot of %v immediately...", sourceInfo)
		manager.scheduleSnapshotNow()
	}

	return resp, nil
}

// buildSourceStatuses is handleSourcesList's own per-source loop, factored out so handleSourcesAllList
// can build the same shape for every connected repo instead of duplicating this logic.
func buildSourceStatuses(rc requestContext, id string, cr *connectedRepo) []*serverapi.SourceStatus {
	out := []*serverapi.SourceStatus{}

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

		markSourceIgnoredFailures(rc, st)
		out = append(out, st)
	}

	_ = id // id is the repo this loop is scoped to; kept for callers that want it in logging/errors later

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

	if srv, ok := rc.srv.(*Server); ok && srv.options.LocalDB != nil {
		if err := srv.options.LocalDB.Retire(rc.repoID, req.Source.String()); err != nil {
			return nil, internalServerError(err)
		}
	}

	return &serverapi.Empty{}, nil
}

// handleSourcesAllList lists every source across every connected repo, grouped by path (multi-repo
// Stage 6) -- repo-agnostic, like handleReposList, since it is explicitly about every repo at once.
func handleSourcesAllList(_ context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, internalServerError(errors.New("not a *Server"))
	}

	displayNames := map[string]string{}

	if srv.options.LocalDB != nil {
		entries, err := srv.options.LocalDB.Repos()
		if err != nil {
			return nil, internalServerError(err)
		}

		for _, e := range entries {
			displayNames[e.ID] = e.DisplayName
		}
	}

	groups := map[snapshot.SourceInfo]*serverapi.SourceGroup{}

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
			g := groups[st.Source]
			if g == nil {
				g = &serverapi.SourceGroup{Source: st.Source}
				groups[st.Source] = g
			}

			g.Repos = append(g.Repos, &serverapi.RepoSourceStatus{
				RepoID:      id,
				DisplayName: displayNames[id],
				Status:      st,
			})
		}
	}

	srv.serverMutex.RUnlock()

	resp := &serverapi.AllSourcesResponse{
		LocalHost:     localHost,
		LocalUsername: localUsername,
		MultiUser:     multiUser,
		Sources:       []*serverapi.SourceGroup{},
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

	sum := withIgnoredFailures(srv.ignored, st.Source.Path, st.LastSnapshot.RootEntry.DirSummary)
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
