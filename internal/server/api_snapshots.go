package server

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/notification/notifydata"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
	"github.com/kopia/kopia/snapshot/snapshotfs"
)

func handleListSnapshots(ctx context.Context, rc requestContext) (any, *apiError) {
	si := getSnapshotSourceFromURL(rc.req.URL)

	manifestIDs, err := snapshot.ListSnapshotManifests(ctx, rc.rep, &si, nil)
	if err != nil {
		return nil, internalServerError(err)
	}

	manifests, err := snapshot.LoadSnapshots(ctx, rc.rep, manifestIDs)
	if err != nil {
		return nil, internalServerError(err)
	}

	manifests = snapshot.SortByTime(manifests, false)

	resp := &serverapi.SnapshotsResponse{
		Snapshots: []*serverapi.Snapshot{},
		Checks:    []*serverapi.SnapshotCheck{},
	}

	if srv, ok := rc.srv.(*Server); ok {
		resp.Checks = srv.snapshotChecks(ctx, rc.repoID, si, manifests)
	}

	pol, _, _, err := policy.GetEffectivePolicy(ctx, rc.rep, si)
	if err == nil {
		pol.RetentionPolicy.ComputeRetentionReasons(manifests)
	}

	for _, m := range manifests {
		resp.Snapshots = append(resp.Snapshots, convertSnapshotManifest(m))
	}

	if srv, ok := rc.srv.(*Server); ok {
		markIgnoredFailures(srv.rules, si.Path, resp.Snapshots)
	}

	resp.UnfilteredCount = len(resp.Snapshots)

	if rc.queryParam("all") == "" {
		resp.Snapshots = uniqueSnapshots(resp.Snapshots)
		resp.UniqueCount = len(resp.Snapshots)
	} else {
		resp.UniqueCount = len(uniqueSnapshots(resp.Snapshots))
	}

	return resp, nil
}

// handleSnapshotStorageStats reports, for every snapshot of one source, how much data it added to the
// repository. It walks all the snapshots, so the UI asks for it separately from the list.
func handleSnapshotStorageStats(ctx context.Context, rc requestContext) (any, *apiError) {
	si := getSnapshotSourceFromURL(rc.req.URL)

	manifestIDs, err := snapshot.ListSnapshotManifests(ctx, rc.rep, &si, nil)
	if err != nil {
		return nil, internalServerError(err)
	}

	manifests, err := snapshot.LoadSnapshots(ctx, rc.rep, manifestIDs)
	if err != nil {
		return nil, internalServerError(err)
	}

	resp := &serverapi.SnapshotStorageStatsResponse{
		Snapshots: []*serverapi.SnapshotStorageStat{},
	}

	if len(manifests) == 0 {
		return resp, nil
	}

	manifests = snapshot.SortByTime(manifests, false)

	if err := snapshotfs.CalculateStorageStats(ctx, rc.rep, manifests, func(m *snapshot.Manifest) error {
		n := m.StorageStats.NewData

		resp.Snapshots = append(resp.Snapshots, &serverapi.SnapshotStorageStat{
			ID:               m.ID,
			NewBytes:         n.PackedContentBytes,
			NewOriginalBytes: n.OriginalContentBytes,
			NewFiles:         n.FileObjectCount,
			NewDirs:          n.DirObjectCount,
		})

		return nil
	}); err != nil {
		return nil, internalServerError(err)
	}

	return resp, nil
}

func handleDeleteSnapshots(ctx context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.DeleteSnapshotsRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request")
	}

	sm := rc.srv.snapshotAllSourceManagers(rc.repoID)[req.SourceInfo]
	if sm == nil {
		return nil, requestError(serverapi.ErrorNotFound, "unknown source")
	}

	if req.DeleteSourceAndPolicy {
		if apiErr := deleteSourceDataAndPolicy(ctx, rc, req.SourceInfo); apiErr != nil {
			return nil, apiErr
		}

		return &serverapi.Empty{}, nil
	}

	if err := repo.WriteSession(ctx, rc.rep, repo.WriteSessionOptions{
		Purpose: "DeleteSnapshots",
	}, func(ctx context.Context, w repo.RepositoryWriter) error {
		snaps, err := snapshot.LoadSnapshots(ctx, w, req.SnapshotManifestIDs)
		if err != nil {
			return errors.Wrap(err, "unable to load snapshots")
		}

		for _, sn := range snaps {
			if sn.Source != req.SourceInfo {
				return errors.New("source info does not match snapshot source")
			}
		}

		for _, m := range req.SnapshotManifestIDs {
			if err := w.DeleteManifest(ctx, m); err != nil {
				return errors.Wrap(err, "unable to delete snapshot")
			}
		}

		return nil
	}); err != nil {
		// if source deletion failed, refresh the repository to rediscover the source
		rc.srv.Refresh()

		return nil, internalServerError(err)
	}

	return &serverapi.Empty{}, nil
}

// deleteSourceDataAndPolicy stops managing src in this repo and deletes every one of its snapshot
// manifests and its policy, leaving nothing for syncSourcesLocked to rediscover. Shared by
// handleDeleteSnapshots (DeleteSourceAndPolicy: true) and handleSourcesUnassign (KeepSnapshots: false).
func deleteSourceDataAndPolicy(ctx context.Context, rc requestContext, src snapshot.SourceInfo) *apiError {
	if !rc.srv.deleteSourceManager(ctx, rc.repoID, src) {
		return requestError(serverapi.ErrorNotFound, "unknown source")
	}

	if err := repo.WriteSession(ctx, rc.rep, repo.WriteSessionOptions{
		Purpose: "DeleteSourceDataAndPolicy",
	}, func(ctx context.Context, w repo.RepositoryWriter) error {
		manifestIDs, err := snapshot.ListSnapshotManifests(ctx, w, &src, nil)
		if err != nil {
			return errors.Wrap(err, "unable to list snapshots")
		}

		for _, m := range manifestIDs {
			if err := w.DeleteManifest(ctx, m); err != nil {
				return errors.Wrap(err, "unable to delete snapshot")
			}
		}

		return errors.Wrap(policy.RemovePolicy(ctx, w, src), "unable to remove policy")
	}); err != nil {
		// if deletion failed, refresh the repository to rediscover the source
		rc.srv.Refresh()

		return internalServerError(err)
	}

	if srv, ok := rc.srv.(*Server); ok {
		// the manifests just deleted above orphaned whatever content only they referenced -- nudge
		// maintenance to run now rather than leaving it for its next scheduled cycle (still not
		// immediate: see requestManualMaintenance's own doc comment on its safety margin).
		srv.requestManualMaintenance(rc.repoID)

		if err := srv.forgetGenerated(src, rc.repoID); err != nil {
			return internalServerError(err)
		}

		if srv.options.LocalDB != nil {
			if err := srv.options.LocalDB.UnassignSource(rc.repoID, src); err != nil {
				return internalServerError(err)
			}

			if err := srv.options.LocalDB.DeleteCachedSource(rc.repoID, src.String()); err != nil {
				return internalServerError(err)
			}
		}
	}

	return nil
}

func handleEditSnapshots(ctx context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.EditSnapshotsRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request")
	}

	var snaps []*serverapi.Snapshot

	if err := repo.WriteSession(ctx, rc.rep, repo.WriteSessionOptions{
		Purpose: "EditSnapshots",
	}, func(ctx context.Context, w repo.RepositoryWriter) error {
		for _, id := range req.Snapshots {
			snap, err := snapshot.LoadSnapshot(ctx, w, id)
			if err != nil {
				return errors.Wrap(err, "unable to load snapshot")
			}

			changed := false

			if snap.UpdatePins(req.AddPins, req.RemovePins) {
				changed = true
			}

			if req.NewDescription != nil {
				changed = true
				snap.Description = *req.NewDescription
			}

			if changed {
				if err := snapshot.UpdateSnapshot(ctx, w, snap); err != nil {
					return errors.Wrap(err, "error updating snapshot")
				}
			}

			snaps = append(snaps, convertSnapshotManifest(snap))
		}

		return nil
	}); err != nil {
		return nil, internalServerError(err)
	}

	return snaps, nil
}

func forAllSourceManagersMatchingURLFilter(ctx context.Context, managers map[snapshot.SourceInfo]*sourceManager, c func(s *sourceManager, ctx context.Context) serverapi.SourceActionResponse, values url.Values) (any, *apiError) {
	resp := &serverapi.MultipleSourceActionResponse{
		Sources: map[string]serverapi.SourceActionResponse{},
	}

	for src, mgr := range managers {
		if mgr.isRunningReadOnly() {
			continue
		}

		if !sourceMatchesURLFilter(src, values) {
			continue
		}

		resp.Sources[src.String()] = c(mgr, ctx)
	}

	if len(resp.Sources) == 0 {
		return nil, notFoundError("no source matching the provided filters")
	}

	return resp, nil
}

func handleUpload(ctx context.Context, rc requestContext) (any, *apiError) {
	return forAllSourceManagersMatchingURLFilter(ctx, rc.srv.snapshotAllSourceManagers(rc.repoID), (*sourceManager).upload, rc.req.URL.Query())
}

func handleCancel(ctx context.Context, rc requestContext) (any, *apiError) {
	return forAllSourceManagersMatchingURLFilter(ctx, rc.srv.snapshotAllSourceManagers(rc.repoID), (*sourceManager).cancel, rc.req.URL.Query())
}

func handlePause(ctx context.Context, rc requestContext) (any, *apiError) {
	return forAllSourceManagersMatchingURLFilter(ctx, rc.srv.snapshotAllSourceManagers(rc.repoID), (*sourceManager).pause, rc.req.URL.Query())
}

func handleResume(ctx context.Context, rc requestContext) (any, *apiError) {
	return forAllSourceManagersMatchingURLFilter(ctx, rc.srv.snapshotAllSourceManagers(rc.repoID), (*sourceManager).resume, rc.req.URL.Query())
}

func uniqueSnapshots(rows []*serverapi.Snapshot) []*serverapi.Snapshot {
	result := []*serverapi.Snapshot{}
	resultByRootEntry := map[string]*serverapi.Snapshot{}

	for _, r := range rows {
		last := resultByRootEntry[r.RootEntry]
		if last == nil {
			result = append(result, r)
			resultByRootEntry[r.RootEntry] = r
		} else {
			last.RetentionReasons = append(last.RetentionReasons, r.RetentionReasons...)
			last.Pins = append(last.Pins, r.Pins...)
		}
	}

	for _, r := range result {
		r.RetentionReasons = policy.CompactRetentionReasons(r.RetentionReasons)
		r.Pins = policy.CompactPins(r.Pins)
	}

	return result
}

func sourceMatchesURLFilter(src snapshot.SourceInfo, query url.Values) bool {
	if v := query.Get("host"); v != "" && src.Host != v {
		return false
	}

	if v := query.Get("userName"); v != "" && src.UserName != v {
		return false
	}

	if v := query.Get("path"); v != "" && src.Path != v {
		return false
	}

	return true
}

func convertSnapshotManifest(m *snapshot.Manifest) *serverapi.Snapshot {
	e := &serverapi.Snapshot{
		ID:               m.ID,
		Description:      m.Description,
		StartTime:        m.StartTime,
		EndTime:          m.EndTime,
		IncompleteReason: m.IncompleteReason,
		RootEntry:        m.RootObjectID().String(),
		RetentionReasons: append([]string{}, m.RetentionReasons...),
		Pins:             append([]string{}, m.Pins...),
	}

	if re := m.RootEntry; re != nil {
		e.Summary = re.DirSummary
	}

	return e
}

// markIgnoredFailures flags the failed files of each snapshot that an ignore rule covers and takes them out of
// the failed count, so a covered failure no longer shows as one. The snapshot records themselves are untouched:
// the summaries are copied.
func markIgnoredFailures(store *rules.Store, source string, snaps []*serverapi.Snapshot) {
	for _, snap := range snaps {
		snap.Summary = withIgnoredFailures(store, source, snap.Summary)
	}
}

// withIgnoredFailures returns a copy of the summary with the failures that ignore rules cover flagged and taken
// out of the failed count; the summary itself when there is nothing to change.
func withIgnoredFailures(store *rules.Store, source string, sum *fs.DirectorySummary) *fs.DirectorySummary {
	if store == nil || sum == nil || len(sum.FailedEntries) == 0 || len(store.Rules()) == 0 {
		return sum
	}

	fails := make([]rules.Failure, len(sum.FailedEntries))
	for i, e := range sum.FailedEntries {
		fails[i] = rules.Failure{Path: e.EntryPath, Error: e.Error}
	}

	covered, n := store.Covered(source, fails)

	out := *sum
	out.FailedEntries = make([]*fs.EntryWithError, len(sum.FailedEntries))

	for i, e := range sum.FailedEntries {
		c := *e
		c.Ignored = covered[i]
		out.FailedEntries[i] = &c
	}

	out.FatalErrorCount = max(0, out.FatalErrorCount-n)
	out.IgnoredByRule = n

	return &out
}

// withoutIgnoredFailures returns the snapshot result as a report should see it: the failures that ignore rules
// cover are not counted, so a snapshot whose only failures are ignored is reported as a success.
func withoutIgnoredFailures(store *rules.Store, source string, mwe *notifydata.ManifestWithError) *notifydata.ManifestWithError {
	re := mwe.Manifest.RootEntry
	if re == nil {
		return mwe
	}

	sum := withIgnoredFailures(store, source, re.DirSummary)
	if sum == re.DirSummary {
		return mwe
	}

	out := *mwe
	root := *re
	root.DirSummary = sum
	out.Manifest.RootEntry = &root

	return &out
}
