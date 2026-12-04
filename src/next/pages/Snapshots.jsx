import React, { use, useLayoutEffect, useMemo, useRef, useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import Modal from "react-bootstrap/Modal";
import Spinner from "react-bootstrap/Spinner";
import { Link } from "react-router";
import { SnapshotFrequency } from "../../components/SnapshotFrequency";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { policyEditorURL } from "../../utils/policyutil";
import { api, errorMessage } from "../api";
import { formatLongDateTime } from "../format";
import { useLoad } from "../hooks";
import { repoPath } from "../repository";
import { loadRepos } from "../repos";
import {
  cancelSnapshot,
  createSource,
  failedSummary,
  historyUrl,
  loadAllSources,
  ownerName,
  sourceQueryStringParams,
  sourceString,
  startSnapshot,
  syncRepository,
  unassignSource,
  uploadProgress,
} from "../snapshots";
import {
  DateTimeText,
  FailedBadge,
  FailedFilesDialog,
  FromLink,
  Loaded,
  Notice,
  Page,
  SizeText,
  StatusBadge,
  Toolbar,
  VerifyDialog,
} from "../ui";
import { groupVerifications, loadSourceVerifications, loadVerifications, verifySnapshots } from "../verification";

/** What a finished verification covered, for the Last verify column's hover. */
function verifyTip(v) {
  return v.mode === "new" ? "New data" : v.mode === "sample" ? v.percent + "% of all files" : "All files";
}

const LOCAL = "local";
const ALL = "all";

/** The worst/latest across every repo a source is assigned to: a plain precedence, not the full healthState
 * design -- good enough for a collapsed row that expands to the real per-repo detail on click. Status
 * itself is no longer rolled up into a separate text badge here -- the per-target chips (chipKind below)
 * already carry it, one per target, so a single aggregate would only duplicate or conflict with them. */
function rollup(repos) {
  const withSnapshot = repos.filter((r) => r.status.lastSnapshot);
  const totalSize = withSnapshot.reduce((n, r) => n + (r.status.lastSnapshot.stats?.totalSize ?? 0), 0);
  const newest = withSnapshot.reduce(
    (best, r) => (!best || r.status.lastSnapshot.startTime > best ? r.status.lastSnapshot.startTime : best),
    null,
  );
  return { totalSize: withSnapshot.length ? totalSize : undefined, newest };
}

/** green = fresh success, yellow = informational (paused/deferred/never-yet-snapshotted/checked-unchanged),
 * red = an actual problem (overdue). Drives both a chip's dot color and its tooltip text below. */
function chipKind(s) {
  if (s.overdue) {
    return "err";
  }
  if (s.status === "PAUSED" || s.deferredReason || (s.lastSnapshot && s.lastRun && s.lastRunUnchanged)) {
    return "warn";
  }
  return s.lastSnapshot ? "ok" : "warn";
}

function chipStatusDetail(s) {
  if (s.status === "PAUSED") {
    return "Paused";
  }
  if (s.overdue) {
    return "Overdue";
  }
  if (s.deferredReason) {
    return "Deferred — " + s.deferredReason;
  }
  if (s.lastSnapshot && s.lastRun && s.lastRunUnchanged) {
    return "Checked, unchanged";
  }
  return s.lastSnapshot ? "Up to date" : "No snapshot yet";
}

/** The one, always-present way to see a Target's own history -- history is per-target (each one is an
 * independent repository), so this always carries repoID, never just the source alone. */
function ViewSnapshotsButton({ source, repoID }) {
  return (
    <Button as={FromLink} size="sm" variant="secondary" to={historyUrl(source, repoID)} data-testid="view-snapshots">
      View Snapshots
    </Button>
  );
}

function SourceActions({ status, source, repoID, onStart, onCancel, onVerify, verifyRunning, base2 }) {
  switch (status.status) {
    case "PENDING":
      return (
        <span className="nx-inline">
          <span title="Starts after the previous snapshot finishes">
            <Spinner animation="border" size="sm" variant="secondary" data-testid="snapshot-pending" /> Pending
          </span>
          <ViewSnapshotsButton source={source} repoID={repoID} />
        </span>
      );
    case "UPLOADING":
      return (
        <span className="nx-inline" data-testid="snapshot-uploading">
          <Spinner animation="border" size="sm" variant="primary" />
          <span className="nx-num" title={status.upload?.directory}>
            {uploadProgress(status.upload, base2)}
          </span>
          {status.currentTask && <FromLink to={"/tasks/" + status.currentTask}>Details</FromLink>}
          <Button size="sm" variant="secondary" onClick={() => onCancel(source, repoID)}>
            Cancel
          </Button>
          <ViewSnapshotsButton source={source} repoID={repoID} />
        </span>
      );
    default:
      return (
        <span className="nx-inline">
          <Button
            as={FromLink}
            size="sm"
            variant="secondary"
            to={policyEditorURL(source, undefined, repoID)}
            data-testid="edit-policy"
          >
            Policy
          </Button>
          {status.lastSnapshot && (
            <Button
              size="sm"
              variant="secondary"
              data-testid="verify-source"
              title={
                verifyRunning
                  ? "A verify is already running for this source"
                  : "Read back this source's latest snapshot to confirm it's intact"
              }
              disabled={verifyRunning}
              onClick={() => onVerify(status, repoID)}
            >
              Verify
            </Button>
          )}
          <Button size="sm" variant="secondary" data-testid="snapshot-now" onClick={() => onStart(source, repoID)}>
            Snapshot now
          </Button>
          <ViewSnapshotsButton source={source} repoID={repoID} />
        </span>
      );
  }
}

/** The defined policy of this source on one of its already-assigned targets, or {} if none has one --
 * the seed for a newly-assigned target, so it starts from what the user already configured instead of
 * silently falling through to that target's own independent defaults. Tries each existing target in
 * turn since not every one necessarily has an explicit override. */
async function copyPolicyFrom(existingRepoIds, source) {
  const qs = sourceQueryStringParams(source);
  for (const repoID of existingRepoIds) {
    try {
      const r = await api.get(repoPath(repoID, "/api/v1/policy") + "?" + qs);
      return r.data;
    } catch {
      // no defined policy there, or some other failure -- try the next target
    }
  }
  return {};
}

/** Lets the user add or remove repos for an already-created source. Removing one asks keep-or-delete,
 * since (unlike New Source's checklist) there is real data at stake once a repo is already assigned. */
function AssignReposDialog({ group, repos, onClose, onSaved }) {
  const original = useMemo(() => group.repos.map((r) => r.repoId), [group]);
  const [selected, setSelected] = useState(original);
  const [removals, setRemovals] = useState(null); // ids to remove, once Save finds some -- asks keep/delete
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(null);

  const toggle = (id) => setSelected((sel) => (sel.includes(id) ? sel.filter((x) => x !== id) : [...sel, id]));

  const added = selected.filter((id) => !original.includes(id));

  const apply = async (removedIds, keepSnapshots) => {
    setBusy(true);
    setError(null);
    try {
      const seedPolicy = added.length > 0 ? await copyPolicyFrom(original, group.source) : {};
      await Promise.all([
        ...added.map((id) => createSource(id, { path: group.source.path, createSnapshot: false, policy: seedPolicy })),
        ...removedIds.map((id) => unassignSource(id, group.source, keepSnapshots)),
      ]);
      onSaved();
      onClose();
    } catch (e) {
      setBusy(false);
      setRemovals(null);
      setError(errorMessage(e));
    }
  };

  const save = () => {
    const toRemove = original.filter((id) => !selected.includes(id));
    if (toRemove.length === 0) {
      apply([], false);
    } else {
      setRemovals(toRemove);
    }
  };

  if (removals) {
    const names = removals.map((id) => repos.find((r) => r.id === id)?.displayName || id);
    return (
      <Modal show onHide={() => !busy && setRemovals(null)}>
        <Modal.Header closeButton>
          <Modal.Title as="h2" className="fs-5">
            Removing from {names.join(", ")}
          </Modal.Title>
        </Modal.Header>
        <Modal.Body>
          {error && (
            <Notice kind="error" onClose={() => setError(null)}>
              {error}
            </Notice>
          )}
          Keep what has already been snapshotted there (no new snapshot will ever be taken there again), or
          delete it outright?
        </Modal.Body>
        <Modal.Footer>
          <Button variant="secondary" disabled={busy} onClick={() => setRemovals(null)}>
            Back
          </Button>
          <Button variant="danger" disabled={busy} data-testid="assign-delete" onClick={() => apply(removals, false)}>
            Delete snapshots
          </Button>
          <Button variant="primary" disabled={busy} data-testid="assign-keep" onClick={() => apply(removals, true)}>
            Keep snapshots
          </Button>
        </Modal.Footer>
      </Modal>
    );
  }

  return (
    <Modal show onHide={onClose}>
      <Modal.Header closeButton>
        <Modal.Title as="h2" className="fs-5">
          Manage targets for {group.source.path}
        </Modal.Title>
      </Modal.Header>
      <Modal.Body>
        {error && (
          <Notice kind="error" onClose={() => setError(null)}>
            {error}
          </Notice>
        )}
        <div className="nx-stack">
          {repos.map((r) => (
            <Form.Check
              key={r.id}
              id={"assign-repo-" + r.id}
              label={
                <span style={{ display: "flex", flexDirection: "column" }}>
                  <span>{r.displayName || r.id}</span>
                  {r.description && <span className="nx-muted small">{r.description}</span>}
                </span>
              }
              checked={selected.includes(r.id)}
              onChange={() => toggle(r.id)}
              data-testid={"assign-repo-check-" + r.id}
            />
          ))}
        </div>
      </Modal.Body>
      <Modal.Footer>
        <Button variant="secondary" onClick={onClose}>
          Cancel
        </Button>
        <Button variant="primary" disabled={busy} data-testid="assign-save" onClick={save}>
          Save
        </Button>
      </Modal.Footer>
    </Modal>
  );
}

/** Removes a source from every target it's currently assigned to -- the collapsed row's own "Delete",
 * for when the user wants it gone everywhere rather than picking targets one at a time via Manage Targets. */
function DeleteSourceDialog({ group, busy, error, onKeep, onDelete, onCancel }) {
  const names = group.repos.map((r) => r.displayName || r.repoId);
  return (
    <Modal show onHide={() => !busy && onCancel()}>
      <Modal.Header closeButton>
        <Modal.Title as="h2" className="fs-5">
          Remove {group.source.path}
        </Modal.Title>
      </Modal.Header>
      <Modal.Body>
        {error && (
          <Notice kind="error" onClose={() => {}}>
            {error}
          </Notice>
        )}
        Remove this source from {names.join(", ")}. Keep what has already been snapshotted there (no new snapshot
        will ever be taken there again), or delete it outright?
      </Modal.Body>
      <Modal.Footer>
        <Button variant="secondary" disabled={busy} onClick={onCancel}>
          Cancel
        </Button>
        <Button variant="danger" disabled={busy} data-testid="delete-source-delete" onClick={onDelete}>
          Delete snapshots
        </Button>
        <Button variant="primary" disabled={busy} data-testid="delete-source-keep" onClick={onKeep}>
          Keep snapshots
        </Button>
      </Modal.Footer>
    </Modal>
  );
}

export function Snapshots() {
  const prefs = use(UIPreferencesContext);
  const state = useLoad(loadAllSources, [], { refreshMs: 3000 });
  // the full registry, not just the repos a source happens to be assigned to -- Manage Targets' checklist
  // needs every registered target, and chip tooltips need each one's connection description.
  const repos = useLoad(loadRepos, []);
  const repoDescriptions = useMemo(
    () => Object.fromEntries((repos.data ?? []).map((r) => [r.id, r.description])),
    [repos.data],
  );
  const [owner, setOwner] = useState(prefs.defaultSnapshotViewAll ? ALL : LOCAL);
  const [failures, setFailures] = useState(null);
  const [message, setMessage] = useState(null);
  const [syncing, setSyncing] = useState(false);
  const [verifying, setVerifying] = useState(null); // [{status, repoID}, ...] offered the verify dialog -- one
  // entry for a single target's own Verify button, one per eligible target for the collapsed row's bulk Verify
  const [verifyBusy, setVerifyBusy] = useState(false);
  const [expanded, setExpanded] = useState(() => new Set());
  const [assigning, setAssigning] = useState(null); // the SourceGroup being edited
  const [deleting, setDeleting] = useState(null); // the SourceGroup pending removal from every assigned target
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [deleteError, setDeleteError] = useState(null);
  const base2 = !!prefs.bytesStringBase2;

  const lastSnapshotIds = useMemo(
    () =>
      (state.data?.sources ?? []).flatMap((g) => g.repos.map((r) => r.status.lastSnapshot?.id)).filter(Boolean),
    [state.data],
  );
  // each (repo, source)'s own latest verification, keyed by its last snapshot's id -- the same data and the
  // same groupVerifications shape the History page's VerifiedCell already reads.
  const verif = useLoad(() => loadVerifications(lastSnapshotIds), [lastSnapshotIds.join(",")], {
    enabled: lastSnapshotIds.length > 0,
    refreshMs: 5000,
  });
  const verified = useMemo(() => groupVerifications(verif.data), [verif.data]);

  const sourceStrings = useMemo(() => (state.data?.sources ?? []).map((g) => sourceString(g.source)), [state.data]);
  const srcVerif = useLoad(() => loadSourceVerifications(sourceStrings), [sourceStrings.join(",")], {
    enabled: sourceStrings.length > 0,
    refreshMs: 5000,
  });
  const latestBySource = useMemo(
    () => Object.fromEntries((srcVerif.data?.verifications ?? []).map((v) => [v.source, v])),
    [srcVerif.data],
  );

  const act = (promise, failure) =>
    promise.then(state.refresh).catch((e) => setMessage({ kind: "error", text: failure + errorMessage(e) }));

  const startVerify = (mode, percent) => {
    setVerifyBusy(true);
    Promise.all(verifying.map((v) => verifySnapshots([v.status.lastSnapshot.id], mode, percent, v.repoID)))
      .then((results) => {
        const started = results.reduce((n, r) => n + r.started.length, 0);
        setVerifying(null);
        setMessage({
          kind: "success",
          text: started
            ? `Verifying ${started === 1 ? "the latest snapshot" : started + " snapshots"}. Progress shows on the Tasks page.`
            : "That verification is already queued or running.",
        });
        verif.reload();
      })
      .catch((e) => setMessage({ kind: "error", text: "Not started: " + errorMessage(e) }))
      .finally(() => setVerifyBusy(false));
  };

  const removeEverywhere = (keepSnapshots) => {
    setDeleteBusy(true);
    setDeleteError(null);
    Promise.all(deleting.repos.map((r) => unassignSource(r.repoId, deleting.source, keepSnapshots)))
      .then(() => {
        setDeleting(null);
        setDeleteBusy(false);
        state.refresh();
      })
      .catch((e) => {
        setDeleteBusy(false);
        setDeleteError(errorMessage(e));
      });
  };

  const sync = () => {
    setSyncing(true);
    syncRepository()
      .then(state.refresh)
      .catch((e) => setMessage({ kind: "error", text: "Not synchronized: " + errorMessage(e) }))
      .finally(() => setSyncing(false));
  };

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

  // Lines up each expanded row's per-repo sub-table under the outer table's "Repositories" column --
  // measured from the real DOM rather than assumed, since the Folder/Owner columns' width varies with
  // content and Owner only shows up for multi-user "Everyone" view.
  const outerTableRef = useRef(null);
  const repoColRef = useRef(null);
  const [subTableIndent, setSubTableIndent] = useState(0);
  useLayoutEffect(() => {
    const measure = () => {
      if (outerTableRef.current && repoColRef.current) {
        setSubTableIndent(
          repoColRef.current.getBoundingClientRect().left - outerTableRef.current.getBoundingClientRect().left,
        );
      }
    };
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, [state.data, owner]);

  return (
    <Page
      title="Sources"
      actions={
        <>
          <Button variant="secondary" onClick={sync} disabled={syncing} title="Fetch the latest from the repository">
            {syncing ? "Synchronizing" : "Synchronize"}
          </Button>
          <Button as={Link} variant="primary" to="/snapshots/new" data-testid="new-snapshot">
            New source
          </Button>
        </>
      }
    >
      {message && (
        <Notice kind={message.kind} onClose={() => setMessage(null)}>
          {message.text}
        </Notice>
      )}
      <Loaded state={state}>
        {(d) => {
          const local = d.localUsername + "@" + d.localHost;
          const groups = d.sources.filter((g) => owner === ALL || ownerName(g.source) === local);
          const showOwner = d.multiUser && owner === ALL;
          const allStatuses = d.sources.flatMap((g) => g.repos.map((r) => r.status));

          return (
            <>
              <Toolbar>
                {d.multiUser && (
                  <Toolbar.Group label="Show">
                    <Form.Select
                      size="sm"
                      aria-label="Owner"
                      value={owner}
                      onChange={(e) => chooseOwner(e.target.value)}
                    >
                      <option value={LOCAL}>{local}</option>
                      <option value={ALL}>Everyone</option>
                    </Form.Select>
                  </Toolbar.Group>
                )}
                <Toolbar.Group label="Schedule">
                  <SnapshotFrequency sources={allStatuses} onSaved={state.refresh} />
                </Toolbar.Group>
              </Toolbar>
              <div className="nx-table-scroll">
                <table
                  className="nx-table"
                  aria-label="snapshot sources"
                  data-testid="snapshot-sources-table"
                  ref={outerTableRef}
                >
                  <thead>
                    <tr>
                      <th>Folder</th>
                      {showOwner && <th>Owner</th>}
                      <th ref={repoColRef}>Targets</th>
                      <th className="end">Logical size</th>
                      <th>Last snapshot</th>
                      <th className="end">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {groups.length === 0 && (
                      <tr>
                        <td colSpan={showOwner ? 6 : 5}>Nothing is backed up yet.</td>
                      </tr>
                    )}
                    {groups.map((g) => {
                      const id = sourceString(g.source);
                      const isExpanded = expanded.has(id);
                      const r = rollup(g.repos);
                      const verifiable = g.repos.filter((repo) => repo.status.lastSnapshot);
                      return (
                        <React.Fragment key={id}>
                          <tr
                            className={"nx-clickable" + (isExpanded ? " selected" : "")}
                            onClick={() => toggleExpanded(id)}
                            data-testid="source-group-row"
                          >
                            <td>
                              <Link
                                to={historyUrl(g.source)}
                                title="Show the snapshots of this folder"
                                onClick={(e) => e.stopPropagation()}
                              >
                                <span className="nx-path">{g.source.path}</span> {"›"}
                              </Link>
                            </td>
                            {showOwner && <td>{ownerName(g.source)}</td>}
                            <td>
                              {g.repos.length === 0 ? (
                                <span className="nx-chip nx-chip-unset" title="No target assigned yet">
                                  unset
                                </span>
                              ) : (
                                g.repos.map((repo) => {
                                  const name = repo.displayName || repo.repoId;
                                  const conn = repoDescriptions[repo.repoId];
                                  return (
                                    <span
                                      key={repo.repoId}
                                      className={"nx-chip nx-chip-" + chipKind(repo.status)}
                                      title={`${name}${conn ? " — " + conn : ""}\n${chipStatusDetail(repo.status)}`}
                                    >
                                      <span className="nx-chip-dot" aria-hidden="true" />
                                      {name}
                                    </span>
                                  );
                                })
                              )}
                            </td>
                            <td className="end">
                              {r.totalSize !== undefined ? (
                                <>
                                  <SizeText bytes={r.totalSize} />
                                  <FailedBadge
                                    summ={failedSummary({
                                      source: g.source,
                                      lastSnapshot:
                                        g.repos.find((repo) => repo.status.lastSnapshot?.rootEntry?.summ?.numFailed || repo.status.lastSnapshot?.rootEntry?.summ?.ignored)
                                          ?.status.lastSnapshot ?? g.repos[0]?.status.lastSnapshot,
                                    })}
                                    onOpen={setFailures}
                                  />
                                </>
                              ) : (
                                <span className="nx-muted">{"—"}</span>
                              )}
                            </td>
                            <td>
                              {r.newest ? (
                                <DateTimeText value={r.newest} ago />
                              ) : (
                                <span className="nx-muted">none yet</span>
                              )}
                            </td>
                            <td className="end" onClick={(e) => e.stopPropagation()}>
                              <span className="nx-inline">
                                <Button
                                  size="sm"
                                  variant="secondary"
                                  data-testid="snapshot-now-all"
                                  disabled={g.repos.length === 0}
                                  onClick={() =>
                                    act(
                                      Promise.all(g.repos.map((repo) => startSnapshot(g.source, repo.repoId))),
                                      "Not started: ",
                                    )
                                  }
                                >
                                  Snap
                                </Button>
                                <Button
                                  size="sm"
                                  variant="secondary"
                                  data-testid="verify-source-all"
                                  disabled={verifiable.length === 0}
                                  title={verifiable.length === 0 ? "No snapshot to verify yet" : undefined}
                                  onClick={() =>
                                    setVerifying(verifiable.map((repo) => ({ status: repo.status, repoID: repo.repoId })))
                                  }
                                >
                                  Verify
                                </Button>
                                <Button
                                  size="sm"
                                  variant="danger"
                                  data-testid="delete-source"
                                  disabled={g.repos.length === 0}
                                  onClick={() => setDeleting(g)}
                                >
                                  Delete
                                </Button>
                                <Button
                                  size="sm"
                                  variant="secondary"
                                  data-testid="edit-assignment"
                                  onClick={() => setAssigning(g)}
                                >
                                  Targets
                                </Button>
                              </span>
                            </td>
                          </tr>
                          {isExpanded && (
                            <tr className="nx-expand-row">
                              <td colSpan={showOwner ? 6 : 5}>
                                <div className="nx-table-scroll">
                                  <table
                                    className="nx-table nx-table-compact nx-table-indent"
                                    aria-label={"repos for " + id}
                                    style={{ "--nx-indent": subTableIndent + "px" }}
                                  >
                                    <thead>
                                      <tr>
                                        <th>Target</th>
                                        <th className="end">Logical size</th>
                                        <th>Last snapshot</th>
                                        <th>Last verify</th>
                                        <th className="end">Actions</th>
                                      </tr>
                                    </thead>
                                    <tbody>
                                      {g.repos.map((repo) => {
                                        const s = repo.status;
                                        const paused = s.status === "PAUSED";
                                        const checkedSinceUnchanged = !!(s.lastSnapshot && s.lastRun && s.lastRunUnchanged);
                                        const v = latestBySource[sourceString(g.source)];
                                        const supersededSince = s.lastSnapshot && v && v.snapshotId !== s.lastSnapshot.id;
                                        return (
                                          <tr key={repo.repoId} data-testid="repo-status-row">
                                            <td>{repo.displayName || repo.repoId}</td>
                                            <td className="end">
                                              {s.lastSnapshot ? (
                                                <SizeText bytes={s.lastSnapshot.stats?.totalSize} />
                                              ) : (
                                                <span className="nx-muted">{"—"}</span>
                                              )}
                                            </td>
                                            <td>
                                              <span className="nx-inline">
                                                {s.lastSnapshot ? (
                                                  <DateTimeText value={s.lastSnapshot.startTime} ago />
                                                ) : (
                                                  <span className="nx-muted">none yet</span>
                                                )}
                                                {paused && <StatusBadge kind="warning">paused</StatusBadge>}
                                                {!paused && s.deferredReason && (
                                                  <StatusBadge kind="warning" title={s.deferredReason}>
                                                    deferred
                                                  </StatusBadge>
                                                )}
                                                {!paused && s.overdue && <StatusBadge kind="error">overdue</StatusBadge>}
                                                {!paused && !s.overdue && checkedSinceUnchanged && (
                                                  <StatusBadge
                                                    kind="ok"
                                                    title={`Checked ${formatLongDateTime(s.lastRun)} -- nothing had changed since`}
                                                  >
                                                    checked, unchanged
                                                  </StatusBadge>
                                                )}
                                              </span>
                                            </td>
                                            <td>
                                              {!srcVerif.data ? (
                                                <span className="nx-muted">{"—"}</span>
                                              ) : !v ? (
                                                <span className="nx-muted">never</span>
                                              ) : (
                                                <span className="nx-inline">
                                                  <DateTimeText value={v.finishedAt} ago title={verifyTip(v)} />
                                                  {supersededSince && (
                                                    <FromLink
                                                      to={historyUrl(g.source, repo.repoId)}
                                                      title={`Checked the snapshot that was then latest, from ${formatLongDateTime(v.finishedAt)} -- a newer snapshot has been taken since`}
                                                    >
                                                      <StatusBadge kind="ok">{"★"}</StatusBadge>
                                                    </FromLink>
                                                  )}
                                                </span>
                                              )}
                                            </td>
                                            <td className="end">
                                              <SourceActions
                                                status={s}
                                                source={g.source}
                                                repoID={repo.repoId}
                                                base2={base2}
                                                onStart={(src, id) => act(startSnapshot(src, id), "Not started: ")}
                                                onCancel={(src, id) => act(cancelSnapshot(src, id), "Not cancelled: ")}
                                                onVerify={(status, repoID) => setVerifying([{ status, repoID }])}
                                                verifyRunning={(verified[s.lastSnapshot?.id]?.running?.length ?? 0) > 0}
                                              />
                                            </td>
                                          </tr>
                                        );
                                      })}
                                    </tbody>
                                  </table>
                                </div>
                              </td>
                            </tr>
                          )}
                        </React.Fragment>
                      );
                    })}
                  </tbody>
                </table>
              </div>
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
      {assigning && (
        <AssignReposDialog
          group={assigning}
          repos={repos.data ?? []}
          onClose={() => setAssigning(null)}
          onSaved={state.refresh}
        />
      )}
      {deleting && (
        <DeleteSourceDialog
          group={deleting}
          busy={deleteBusy}
          error={deleteError}
          onCancel={() => !deleteBusy && setDeleting(null)}
          onKeep={() => removeEverywhere(true)}
          onDelete={() => removeEverywhere(false)}
        />
      )}
    </Page>
  );
}
