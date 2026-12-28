import React, { use, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import { Link } from "react-router";
import { SnapshotFrequency } from "../../components/SnapshotFrequency";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { errorMessage } from "../api";
import { POLL, useAction, useLoad, useNotice } from "../hooks";
import { loadRepos, repoLabel } from "../repos";
import {
  failedSummary,
  historyUrl,
  loadAllSources,
  localOwner,
  ownerName,
  sourceString,
  startSnapshot,
  syncRepositories,
} from "../snapshots";
import {
  Chip,
  ChipHint,
  DataTable,
  DateTimeText,
  FailedBadge,
  FailedFilesDialog,
  Loaded,
  Muted,
  NoticeBar,
  Page,
  Select,
  SizeText,
  Toolbar,
  VerifyDialog,
} from "../ui";
import { AddSourceDialog } from "../sources/AddSourceDialog";
import { DeleteSourceDialog, RemoveTargetDialog } from "../sources/SourceDialogs";
import { SourceTargets } from "../sources/SourceTargets";
import { TargetsDialog } from "../sources/TargetsDialog";
import { chipKind, chipStatusDetail, rollup, scheduleHint, verifyProblem, verifyTip } from "../sources/status";
import { groupVerifications, loadSourceVerifications, loadVerificationsOf, verifySnapshots } from "../verification";

const LOCAL = "local";
const ALL = "all";

export function Sources() {
  const prefs = use(UIPreferencesContext);
  const state = useLoad(loadAllSources, [], { refreshMs: POLL.live });
  // the full registry, not just the repos a source happens to be assigned to -- Manage Targets' checklist
  // needs every registered target, and chip tooltips need each one's connection description.
  const repos = useLoad(loadRepos, []);
  const repoDescriptions = useMemo(
    () => Object.fromEntries((repos.data ?? []).map((r) => [r.id, r.description])),
    [repos.data],
  );
  const [owner, setOwner] = useState(prefs.defaultSnapshotViewAll ? ALL : LOCAL);
  const [failures, setFailures] = useState(null);
  const notice = useNotice();
  const { busy: syncing, run: runSync } = useAction(notice);
  const { run: runAct } = useAction(notice);
  const [verifying, setVerifying] = useState(null); // [{status, repoID}] offered the verify dialog, for the
  // one target whose own Verify button was clicked
  const { busy: verifyBusy, run: runVerify } = useAction(notice);
  const [expanded, setExpanded] = useState(() => new Set());
  const [assigning, setAssigning] = useState(null); // path of the source whose targets are open
  const [addingSource, setAddingSource] = useState(false);
  const [deleting, setDeleting] = useState(null); // the SourceGroup being deleted entirely
  const [removingTarget, setRemovingTarget] = useState(null); // {source, repoId, repoName}, a sub-row's own Delete

  const lastSnapshots = useMemo(
    () =>
      (state.data?.sources ?? [])
        .flatMap((g) => g.repos.map((r) => ({ repoID: r.repoId, snapshotId: r.status?.lastSnapshot?.id })))
        .filter((x) => x.snapshotId),
    [state.data],
  );
  // each (repo, source)'s own latest verification, keyed by its last snapshot's id -- the same data and the
  // same groupVerifications shape the History page's VerifiedCell already reads.
  const verif = useLoad(
    () => loadVerificationsOf(lastSnapshots),
    [lastSnapshots.map((x) => x.repoID + "/" + x.snapshotId).join(",")],
    {
      enabled: lastSnapshots.length > 0,
      refreshMs: POLL.brisk,
    },
  );
  const verified = useMemo(() => groupVerifications(verif.data), [verif.data]);

  const sourceStrings = useMemo(() => (state.data?.sources ?? []).map((g) => sourceString(g.source)), [state.data]);
  const srcVerif = useLoad(() => loadSourceVerifications(sourceStrings), [sourceStrings.join(",")], {
    enabled: sourceStrings.length > 0,
    refreshMs: POLL.brisk,
  });
  // keyed by "source|repoId" -- the same source can back up to several independent targets, each with its
  // own verification history (see LatestVerificationOfSources), so a target's own row must never fall back
  // to a sibling target's record.
  const latestByTarget = useMemo(
    () => Object.fromEntries((srcVerif.data?.verifications ?? []).map((v) => [v.source + "|" + v.repoId, v])),
    [srcVerif.data],
  );
  // the latest verify task of a target when it didn't succeed -- same key as latestByTarget
  const attemptByTarget = useMemo(
    () => Object.fromEntries((srcVerif.data?.attempts ?? []).map((a) => [a.source + "|" + a.repoId, a])),
    [srcVerif.data],
  );
  /** why a target's verify may need attention, or null (see verifyProblem) */
  const verifyIssue = (source, repoId) => {
    const key = sourceString(source) + "|" + repoId;
    return verifyProblem(latestByTarget[key], attemptByTarget[key]);
  };
  // the collapsed row has no single target to key by -- it shows whichever target's verify is most recent,
  // same spirit as rollup()'s "newest across every target."
  const latestBySource = useMemo(() => {
    const m = {};
    for (const v of srcVerif.data?.verifications ?? []) {
      const cur = m[v.source];
      if (!cur || new Date(v.finishedAt) > new Date(cur.finishedAt)) {
        m[v.source] = v;
      }
    }
    return m;
  }, [srcVerif.data]);

  const act = (action, failure) => runAct(action, { fail: failure, then: state.refresh });

  /** The source group row's own Snap button -- fires Snap on every one of its targets at once (just one,
   * for a single-target source) instead of making the user expand the row to click each target's own
   * Snap button in turn. Each target starts independently (same as clicking them one at a time would), so
   * one target being paused, already uploading, or unreachable doesn't block the others -- it's just
   * named in the failure message. */
  const snapAllTargets = (g) =>
    Promise.all(
      g.repos.map((r) =>
        startSnapshot(g.source, r.repoId).then(
          () => null,
          (e) => repoLabel(r) + ": " + errorMessage(e),
        ),
      ),
    ).then((results) => {
      state.refresh();
      const failed = results.filter(Boolean);
      if (failed.length > 0) {
        notice.error("Not started on " + failed.join("; "));
      }
    });

  const startVerify = (mode, percent) =>
    runVerify(
      () => Promise.all(verifying.map((v) => verifySnapshots([v.status.lastSnapshot.id], mode, percent, v.repoID))),
      {
        ok: (results) => {
          const started = results.reduce((n, r) => n + r.started.length, 0);
          return started
            ? `Verifying ${started === 1 ? "the latest snapshot" : started + " snapshots"}. Progress shows on the Tasks page.`
            : "That verification is already queued or running.";
        },
        fail: "Not started",
        then: () => {
          setVerifying(null);
          verif.reload();
        },
      },
    );

  const sync = () =>
    runSync(() => syncRepositories((repos.data ?? []).filter((r) => r.connected).map((r) => r.id)), {
      fail: "Not synchronized",
      then: state.refresh,
    });

  const chooseOwner = (value) => {
    setOwner(value);
    prefs.setDefaultSnapshotViewAll?.(value === ALL);
  };

  const toggleExpanded = (id) =>
    setExpanded((set) => {
      const next = new Set(set);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });

  const assigningGroup = assigning && state.data?.sources.find((g) => g.source.path === assigning);

  return (
    <Page
      title="Sources"
      actions={
        <>
          <Button variant="secondary" onClick={sync} disabled={syncing} title="Fetch the latest from the repository">
            {syncing ? "Synchronizing" : "Synchronize"}
          </Button>
          <Button variant="primary" onClick={() => setAddingSource(true)} data-testid="new-snapshot">
            New source
          </Button>
        </>
      }
    >
      <NoticeBar notice={notice} />
      <Loaded state={state}>
        {(d) => {
          const local = localOwner(d);
          const groups = d.sources.filter((g) => owner === ALL || ownerName(g.source) === local);
          const showOwner = d.multiUser && owner === ALL;
          const allStatuses = d.sources.flatMap((g) => g.repos.map((r) => r.status));
          const targetsContext = {
            srcVerif,
            verified,
            latestByTarget,
            attemptByTarget,
            act,
            setVerifying,
            setRemovingTarget,
          };

          return (
            <>
              <Toolbar>
                {d.multiUser && (
                  <Toolbar.Group label="Show">
                    <Select size="sm" aria-label="Owner" value={owner} onChange={(v) => chooseOwner(v)}>
                      <option value={LOCAL}>{local}</option>
                      <option value={ALL}>Everyone</option>
                    </Select>
                  </Toolbar.Group>
                )}
                <Toolbar.Group label="Schedule">
                  <SnapshotFrequency sources={allStatuses} onSaved={state.refresh} />
                </Toolbar.Group>
              </Toolbar>
              <DataTable
                label="snapshot sources"
                data={groups}
                getRowId={(g) => sourceString(g.source)}
                paged={false}
                emptyText="Nothing is backed up yet."
                data-testid="snapshot-sources-table"
                rowProps={(g) => ({
                  className: "nx-clickable",
                  onClick: () => toggleExpanded(sourceString(g.source)),
                  "data-testid": "source-group-row",
                })}
                rowDetail={(g) =>
                  expanded.has(sourceString(g.source)) && <SourceTargets group={g} {...targetsContext} />
                }
                columns={[
                  { id: "folder", header: "Folder", cell: (g) => <span className="nx-path">{g.source.path}</span> },
                  ...(showOwner ? [{ id: "owner", header: "Owner", cell: (g) => ownerName(g.source) }] : []),
                  {
                    id: "targets",
                    header: "Targets",
                    interactive: true,
                    cell: (g) => (
                      <>
                        {g.repos.length === 0 ? (
                          <Chip kind="unset" title="No target assigned yet">
                            unset
                          </Chip>
                        ) : (
                          g.repos.map((repo) => {
                            const name = repoLabel(repo);
                            const conn = repoDescriptions[repo.repoId];
                            const note = scheduleHint(repo.status);
                            const issue = verifyIssue(g.source, repo.repoId);
                            return (
                              <Chip
                                key={repo.repoId}
                                kind={chipKind(repo.status)}
                                dot
                                note={!!note}
                                hint={!!issue}
                                title={`${name}${conn ? " — " + conn : ""}\n${chipStatusDetail(repo.status)}${note ? "\n* " + note : ""}${issue ? "\n⚠ " + issue : ""}`}
                              >
                                {name}
                              </Chip>
                            );
                          })
                        )}
                      </>
                    ),
                  },
                  {
                    id: "size",
                    header: "Logical size",
                    align: "end",
                    cell: (g) => {
                      const r = rollup(g.repos);
                      return (
                        <>
                          {r.totalSize !== undefined ? (
                            <>
                              <SizeText bytes={r.totalSize} />
                              <FailedBadge
                                summ={failedSummary({
                                  source: g.source,
                                  lastSnapshot:
                                    g.repos.find(
                                      (repo) =>
                                        repo.status?.lastSnapshot?.rootEntry?.summ?.numFailed ||
                                        repo.status?.lastSnapshot?.rootEntry?.summ?.ignored,
                                    )?.status?.lastSnapshot ?? g.repos[0]?.status?.lastSnapshot,
                                })}
                                onOpen={setFailures}
                              />
                            </>
                          ) : (
                            <Muted />
                          )}
                        </>
                      );
                    },
                  },
                  {
                    id: "newest",
                    header: "Last snapshot",
                    cell: (g) => {
                      const r = rollup(g.repos);
                      return <>{r.newest ? <DateTimeText value={r.newest} ago /> : <Muted>none yet</Muted>}</>;
                    },
                  },
                  {
                    id: "verify",
                    header: "Last verify",
                    cell: (g) => {
                      const sourceLastVerify = latestBySource[sourceString(g.source)];
                      const issues = g.repos
                        .map((r) => [repoLabel(r), verifyIssue(g.source, r.repoId)])
                        .filter(([, issue]) => issue);
                      return (
                        <span className="nx-inline">
                          {!srcVerif.data ? (
                            <Muted />
                          ) : !sourceLastVerify ? (
                            <Muted>never</Muted>
                          ) : (
                            <DateTimeText value={sourceLastVerify.finishedAt} ago title={verifyTip(sourceLastVerify)} />
                          )}
                          {issues.length > 0 && (
                            <ChipHint title={issues.map(([name, issue]) => `${name}: ${issue}`).join("\n")} />
                          )}
                        </span>
                      );
                    },
                  },
                  {
                    id: "actions",
                    header: "Actions",
                    align: "end",
                    interactive: true,
                    cell: (g) => (
                      <span className="nx-inline">
                        {g.repos.length > 0 && (
                          <Button
                            size="sm"
                            variant="secondary"
                            data-testid="snapshot-now-all"
                            disabled={g.repos.some(
                              (r) => r.status?.status === "PENDING" || r.status?.status === "UPLOADING",
                            )}
                            title={
                              g.repos.length > 1 ? "Snapshot now on all " + g.repos.length + " targets" : "Snapshot now"
                            }
                            onClick={() => snapAllTargets(g)}
                          >
                            {g.repos.length > 1 ? "Snap all" : "Snap"}
                          </Button>
                        )}
                        {g.repos.length > 0 && (
                          <Button
                            as={Link}
                            size="sm"
                            variant="secondary"
                            data-testid="view-history"
                            title={g.repos.length > 1 ? "History on all " + g.repos.length + " targets" : undefined}
                            to={historyUrl(
                              g.source,
                              g.repos.map((r) => r.repoId),
                            )}
                          >
                            History
                          </Button>
                        )}
                        <Button
                          size="sm"
                          variant="secondary"
                          data-testid="edit-assignment"
                          onClick={() => setAssigning(g.source.path)}
                        >
                          Targets
                        </Button>
                        <Button size="sm" variant="danger" data-testid="delete-source" onClick={() => setDeleting(g)}>
                          Delete source
                        </Button>
                      </span>
                    ),
                  },
                ]}
              />
            </>
          );
        }}
      </Loaded>
      {failures && <FailedFilesDialog summ={failures} onClose={() => setFailures(null)} />}
      {verifying && (
        <VerifyDialog
          count={verifying.length}
          busy={verifyBusy}
          onStart={startVerify}
          onCancel={() => setVerifying(null)}
        />
      )}
      {addingSource && (
        <AddSourceDialog
          onClose={() => setAddingSource(false)}
          onAdded={(path) => {
            setAddingSource(false);
            state.refresh();
            setAssigning(path);
          }}
        />
      )}
      {assigningGroup && (
        <TargetsDialog
          group={assigningGroup}
          repos={repos.data ?? []}
          onClose={() => setAssigning(null)}
          onChanged={state.refresh}
        />
      )}
      {deleting && <DeleteSourceDialog group={deleting} onClose={() => setDeleting(null)} onSaved={state.refresh} />}
      {removingTarget && (
        <RemoveTargetDialog
          source={removingTarget.source}
          repoId={removingTarget.repoId}
          repoName={removingTarget.repoName}
          onClose={() => setRemovingTarget(null)}
          onRemoved={() => {
            setRemovingTarget(null);
            state.refresh();
          }}
        />
      )}
    </Page>
  );
}
