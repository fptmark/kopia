import React, { use, useLayoutEffect, useMemo, useRef, useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import Modal from "react-bootstrap/Modal";
import Spinner from "react-bootstrap/Spinner";
import { Link } from "react-router";
import { SnapshotFrequency } from "../../components/SnapshotFrequency";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { policyEditorURL } from "../../utils/policyutil";
import { errorMessage } from "../api";
import { formatLongDateTime } from "../format";
import { useLoad } from "../hooks";
import { loadRepos } from "../repos";
import {
  cancelSnapshot,
  createSource,
  failedSummary,
  historyUrl,
  loadAllSources,
  ownerName,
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
 * design -- good enough for a collapsed row that expands to the real per-repo detail on click. */
function rollup(repos) {
  const withSnapshot = repos.filter((r) => r.status.lastSnapshot);
  const totalSize = withSnapshot.reduce((n, r) => n + (r.status.lastSnapshot.stats?.totalSize ?? 0), 0);
  const newest = withSnapshot.reduce(
    (best, r) => (!best || r.status.lastSnapshot.startTime > best ? r.status.lastSnapshot.startTime : best),
    null,
  );
  const anyOverdue = repos.some((r) => r.status.overdue);
  const allPaused = repos.length > 0 && repos.every((r) => r.status.status === "PAUSED");
  const anyUploading = repos.some((r) => r.status.status === "UPLOADING" || r.status.status === "PENDING");
  return { totalSize: withSnapshot.length ? totalSize : undefined, newest, anyOverdue, allPaused, anyUploading };
}

function SourceActions({ status, source, repoID, onStart, onCancel, onVerify, verifyRunning, base2 }) {
  switch (status.status) {
    case "PENDING":
      return (
        <span title="Starts after the previous snapshot finishes">
          <Spinner animation="border" size="sm" variant="secondary" data-testid="snapshot-pending" /> Pending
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
              onClick={() => onVerify(status)}
            >
              Verify
            </Button>
          )}
          <Button size="sm" variant="secondary" data-testid="snapshot-now" onClick={() => onStart(source, repoID)}>
            Snapshot now
          </Button>
        </span>
      );
  }
}

/** Lets the user add or remove repos for an already-created source. Removing one asks keep-or-delete,
 * since (unlike New Source's checklist) there is real data at stake once a repo is already assigned. */
function AssignReposDialog({ group, onClose, onSaved }) {
  const repos = useLoad(loadRepos, []);
  const original = useMemo(() => group.repos.map((r) => r.repoId), [group]);
  const [selected, setSelected] = useState(original);
  const [removals, setRemovals] = useState(null); // ids to remove, once Save finds some -- asks keep/delete
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(null);

  const toggle = (id) => setSelected((sel) => (sel.includes(id) ? sel.filter((x) => x !== id) : [...sel, id]));

  const added = selected.filter((id) => !original.includes(id));

  const apply = (removedIds, keepSnapshots) => {
    setBusy(true);
    setError(null);
    Promise.all([
      ...added.map((id) => createSource(id, { path: group.source.path, createSnapshot: false, policy: {} })),
      ...removedIds.map((id) => unassignSource(id, group.source, keepSnapshots)),
    ])
      .then(() => {
        onSaved();
        onClose();
      })
      .catch((e) => {
        setBusy(false);
        setRemovals(null);
        setError(errorMessage(e));
      });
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
    const names = removals.map((id) => repos.data?.find((r) => r.id === id)?.displayName || id);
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
          Edit repositories for {group.source.path}
        </Modal.Title>
      </Modal.Header>
      <Modal.Body>
        {error && (
          <Notice kind="error" onClose={() => setError(null)}>
            {error}
          </Notice>
        )}
        <div className="nx-stack">
          {(repos.data ?? []).map((r) => (
            <Form.Check
              key={r.id}
              id={"assign-repo-" + r.id}
              label={r.displayName || r.id}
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

export function Snapshots() {
  const prefs = use(UIPreferencesContext);
  const state = useLoad(loadAllSources, [], { refreshMs: 3000 });
  const [owner, setOwner] = useState(prefs.defaultSnapshotViewAll ? ALL : LOCAL);
  const [failures, setFailures] = useState(null);
  const [message, setMessage] = useState(null);
  const [syncing, setSyncing] = useState(false);
  const [verifying, setVerifying] = useState(null); // the per-repo status being offered the verify dialog
  const [verifyBusy, setVerifyBusy] = useState(false);
  const [expanded, setExpanded] = useState(() => new Set());
  const [assigning, setAssigning] = useState(null); // the SourceGroup being edited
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
    verifySnapshots([verifying.lastSnapshot.id], mode, percent)
      .then((r) => {
        setVerifying(null);
        setMessage({
          kind: "success",
          text: r.started.length
            ? "Verifying the latest snapshot. Progress shows on the Tasks page."
            : "That verification is already queued or running.",
        });
        verif.reload();
      })
      .catch((e) => setMessage({ kind: "error", text: "Not started: " + errorMessage(e) }))
      .finally(() => setVerifyBusy(false));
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
                      <th ref={repoColRef}>Repositories</th>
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
                              {g.repos.map((repo) => (
                                <span key={repo.repoId} className="nx-chip">
                                  {repo.displayName || repo.repoId}
                                </span>
                              ))}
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
                              <span className="nx-inline">
                                {r.newest ? (
                                  <DateTimeText value={r.newest} ago />
                                ) : (
                                  <span className="nx-muted">none yet</span>
                                )}
                                {r.allPaused && <StatusBadge kind="warning">paused</StatusBadge>}
                                {!r.allPaused && r.anyOverdue && <StatusBadge kind="error">overdue</StatusBadge>}
                              </span>
                            </td>
                            <td className="end" onClick={(e) => e.stopPropagation()}>
                              <Button
                                size="sm"
                                variant="secondary"
                                data-testid="edit-assignment"
                                onClick={() => setAssigning(g)}
                              >
                                Edit assignment
                              </Button>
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
                                        <th>Repository</th>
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
                                                      to={historyUrl(g.source)}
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
                                                onVerify={setVerifying}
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
        <VerifyDialog count={1} busy={verifyBusy} onStart={startVerify} onCancel={() => setVerifying(null)} />
      )}
      {assigning && (
        <AssignReposDialog group={assigning} onClose={() => setAssigning(null)} onSaved={state.refresh} />
      )}
    </Page>
  );
}
