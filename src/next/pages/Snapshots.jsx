import React, { use, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import Modal from "react-bootstrap/Modal";
import Spinner from "react-bootstrap/Spinner";
import { Link, useNavigate } from "react-router";
import { SnapshotFrequency } from "../../components/SnapshotFrequency";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { policyEditorURL } from "../../utils/policyutil";
import { errorMessage } from "../api";
import { generateSTPolicy } from "../exclusions";
import { formatLongDateTime } from "../format";
import { useLoad } from "../hooks";
import { removePolicy, resolveEffectivePolicy, scheduleState } from "../policy/scheduleState";
import { loadRepos, repoLabel, repoNameIn } from "../repos";
import {
  cancelSnapshot,
  createSource,
  failedSummary,
  forgetSource,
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
  Field,
  FromLink,
  Loaded,
  Notice,
  Page,
  SizeText,
  StatusBadge,
  Toolbar,
  TypedKeepDeleteDialog,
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
  const withSnapshot = repos.filter((r) => r.status?.lastSnapshot);
  // An incomplete (e.g. canceled mid-upload) snapshot's stats are a checkpoint's byte count, not real
  // completed data -- summing it into the collapsed row's one Logical size figure would overstate what's
  // actually backed up. The per-target row still shows it, annotated, so it isn't hidden -- just not
  // folded into this aggregate.
  const complete = withSnapshot.filter((r) => !r.status.lastSnapshot.incomplete);
  const totalSize = complete.reduce((n, r) => n + (r.status.lastSnapshot.stats?.totalSize ?? 0), 0);
  const newest = withSnapshot.reduce(
    (best, r) => (!best || r.status.lastSnapshot.startTime > best ? r.status.lastSnapshot.startTime : best),
    null,
  );
  return { totalSize: complete.length ? totalSize : undefined, newest };
}

/** green = healthy (including a checked-and-nothing-changed run -- that's a normal outcome, not something
 * needing attention, and matches the "checked, unchanged" badge's own kind="ok" in the expanded per-target
 * row below), yellow = informational (paused/deferred), red = a real problem -- the last attempt failed
 * outright, overdue, or never snapshotted at all and not otherwise explained by a pause/deferral
 * (unprotected data, not merely "not yet due"). A failed last attempt takes priority over everything else
 * here: an older successful LastSnapshot can otherwise make a source whose most recent try actually broke
 * look perfectly healthy. Whether anything runs *on its own* (manual, or no schedule configured at all) is
 * a separate axis from whether the data itself is healthy right now -- see scheduleHint, rendered as its
 * own small icon alongside this chip rather than folded into it, so an otherwise-healthy unscheduled source
 * doesn't get flattened into a bare "no schedule" chip with no health information at all. Drives both a
 * chip's dot color and its tooltip below. */
function chipKind(s) {
  if (!s) {
    return "warn";
  }
  if (s.lastAttemptFailed) {
    return "err";
  }
  if (s.overdue) {
    return "err";
  }
  if (s.status === "PAUSED" || s.deferredReason) {
    return "warn";
  }
  if (!s.lastSnapshot || s.lastSnapshot.incomplete) {
    return "err";
  }
  return "ok";
}

function chipStatusDetail(s) {
  if (!s) {
    return "No status yet";
  }
  if (s.lastAttemptFailed) {
    return "Last attempt failed" + (s.lastAttemptError ? " — " + s.lastAttemptError : "");
  }
  if (s.status === "PAUSED") {
    return "Paused";
  }
  if (s.overdue) {
    return "Overdue";
  }
  if (s.deferredReason) {
    return "Deferred — " + s.deferredReason;
  }
  if (!s.lastSnapshot) {
    return "No snapshot yet";
  }
  if (s.lastSnapshot.incomplete) {
    return "Last attempt didn't finish — " + s.lastSnapshot.incomplete;
  }
  if (s.lastRun && s.lastRunUnchanged) {
    return "Checked, unchanged";
  }
  return "Up to date";
}

// scheduleHint names why nothing runs on its own, independent of chipKind/chipStatusDetail's health read --
// null when a schedule is actually configured, in which case there's nothing to add here.
function scheduleHint(s) {
  switch (scheduleState(s?.schedule)) {
    case "manual":
      return "Manual — only snapshots when started by hand";
    case "unscheduled":
      return "No snapshot schedule set — nothing runs automatically";
    default:
      return null;
  }
}

/** Policy/Verify/Snap/Delete for one target -- history for this target is the row's own click (see
 * repo-status-row below), not a button here, so it isn't a second, conflicting action on the same row.
 * Delete here only ever removes this one target (see RemoveTargetDialog) -- it's a distinct action from
 * deleting the source itself, which removes the source's own record regardless of which targets it has. */
function SourceActions({
  status,
  source,
  repoID,
  repoName,
  onStart,
  onCancel,
  onVerify,
  onDelete,
  verifyRunning,
  base2,
}) {
  switch (status?.status) {
    case "PENDING":
      return (
        <span className="nx-inline" title="Starts after the previous snapshot finishes">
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
          {status.currentTask && (
            <FromLink to={"/tasks/" + status.currentTask} onClick={(e) => e.stopPropagation()}>
              Details
            </FromLink>
          )}
          <Button
            size="sm"
            variant="secondary"
            onClick={(e) => {
              e.stopPropagation();
              onCancel(source, repoID);
            }}
          >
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
            onClick={(e) => e.stopPropagation()}
          >
            Policy
          </Button>
          {status?.lastSnapshot && (
            <Button
              size="sm"
              variant="secondary"
              data-testid="verify-source"
              title={
                status.lastSnapshot.incomplete
                  ? `The last attempt didn't finish (${status.lastSnapshot.incomplete}) -- nothing complete to verify yet`
                  : verifyRunning
                    ? "A verify is already running for this source"
                    : "Read back this source's latest snapshot to confirm it's intact"
              }
              disabled={verifyRunning || !!status.lastSnapshot.incomplete}
              onClick={(e) => {
                e.stopPropagation();
                onVerify(status, repoID);
              }}
            >
              Verify
            </Button>
          )}
          <Button
            size="sm"
            variant="secondary"
            data-testid="snapshot-now"
            onClick={(e) => {
              e.stopPropagation();
              onStart(source, repoID);
            }}
          >
            Snap
          </Button>
          <Button
            size="sm"
            variant="danger"
            data-testid="delete-target"
            onClick={(e) => {
              e.stopPropagation();
              onDelete(source, repoID, repoName);
            }}
          >
            Delete
          </Button>
        </span>
      );
  }
}

/** The folder name alone, e.g. "Downloads" from "/Users/me/Downloads" -- what the typed-confirmation
 * step below asks for, since it's shorter to type than the full path but still names the real thing. */
function lastPathSegment(path) {
  return path.split("/").filter(Boolean).pop() || path;
}

/** Removing one target from a source -- used both directly (a sub-row's own Delete button) and as the
 * per-target confirmation step AssignReposDialog walks through when it removes several at once. Always
 * scoped to exactly one target: it never touches the source's own record (see DeleteSourceDialog for
 * that, a distinct action). */
function RemoveTargetDialog({ source, repoId, repoName, onClose, onRemoved }) {
  const confirmName = lastPathSegment(source.path);

  return (
    <TypedKeepDeleteDialog
      title={`Remove ${repoName}`}
      confirmName={confirmName}
      onClose={onClose}
      keepLabel="Keep data there"
      deleteLabel="Delete data there"
      nameTestId="confirm-remove-target-name"
      keepTestId="remove-target-keep"
      deleteTestId="remove-target-delete"
      onKeep={() => unassignSource(repoId, source, true).then(onRemoved)}
      onDelete={() => unassignSource(repoId, source, false).then(onRemoved)}
    >
      Stop backing up this source to {repoName}. This only affects {repoName} -- the source stays assigned to any other
      target, even if this is the last one. Keep what has already been snapshotted there (no new snapshot will ever be
      taken there again), or delete its snapshot record now -- the space itself is freed by the next maintenance
      cleanup, not instantly (a cleanup is nudged to run right away, but a safety delay still applies).
    </TypedKeepDeleteDialog>
  );
}

/** Deletes a source entirely, across every target it's currently assigned to -- distinct from removing one
 * target (RemoveTargetDialog), which leaves the source itself (and its other targets) untouched even when
 * it's the last one. A checkbox per currently-assigned target decides, independently, whether that
 * target's data is also deleted or just left as-is; a source with no targets right now shows a plain
 * confirmation since there's nothing per-target to decide. */
function DeleteSourceDialog({ group, onClose, onSaved }) {
  const targets = group.repos;
  const [deleteData, setDeleteData] = useState(() => new Set());
  const [confirmText, setConfirmText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(null);

  const confirmName = lastPathSegment(group.source.path);
  const matched = confirmText === confirmName;

  const toggle = (id) =>
    setDeleteData((s) => {
      const next = new Set(s);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });

  const confirm = async () => {
    setBusy(true);
    setError(null);
    try {
      await Promise.all(targets.map((r) => unassignSource(r.repoId, group.source, !deleteData.has(r.repoId))));
      await forgetSource(group.source);
      onSaved();
      onClose();
    } catch (e) {
      setBusy(false);
      setError(errorMessage(e));
    }
  };

  return (
    <Modal show onHide={() => !busy && onClose()}>
      <Modal.Header closeButton>
        <Modal.Title as="h2" className="fs-5">
          Delete source
        </Modal.Title>
      </Modal.Header>
      <Modal.Body>
        {error && (
          <Notice kind="error" onClose={() => setError(null)}>
            {error}
          </Notice>
        )}
        <p className="nx-muted small">{group.source.path}</p>
        <p>Removes this source entirely, not just one target.</p>
        {targets.length === 0 ? (
          <p className="nx-muted small">
            This source has no targets assigned. Deleting it just removes the row from the Sources list.
          </p>
        ) : (
          <div className="nx-stack">
            {targets.map((r) => (
              <Form.Check
                key={r.repoId}
                id={"delete-target-" + r.repoId}
                label={
                  <span style={{ display: "flex", flexDirection: "column" }}>
                    <span>Also delete the snapshot data on {repoLabel(r)}</span>
                    <span className="nx-muted small">unchecked keeps what is already there</span>
                  </span>
                }
                checked={deleteData.has(r.repoId)}
                onChange={() => toggle(r.repoId)}
                data-testid={"delete-target-check-" + r.repoId}
              />
            ))}
          </div>
        )}
        <Field label={`Type "${confirmName}" to confirm`}>
          {(id) => (
            <Form.Control
              id={id}
              autoFocus
              value={confirmText}
              onChange={(e) => setConfirmText(e.target.value)}
              placeholder={confirmName}
              data-testid="confirm-delete-source-name"
            />
          )}
        </Field>
      </Modal.Body>
      <Modal.Footer>
        <Button variant="secondary" disabled={busy} onClick={onClose}>
          Cancel
        </Button>
        <Button variant="danger" disabled={busy || !matched} data-testid="delete-source-confirm" onClick={confirm}>
          Delete source
        </Button>
      </Modal.Footer>
    </Modal>
  );
}

// policyChoice sentinels. Plain strings would collide with a real repo id (Kopia's legacy/first-registered
// repo is literally id "default"), so these are unique symbols instead.
const TARGET_DEFAULT = Symbol("target-default"); // clear to that target's own default (host/user/global) policy
const GENERATE = Symbol("generate"); // (re-)seed from the Global/Source/Target policy templates
const KEEP = Symbol("keep"); // already-assigned only: leave this target's policy and rules untouched

const rowLabel = (rowId) => {
  switch (rowId) {
    case GENERATE:
      return "Generate from templates";
    case TARGET_DEFAULT:
      return "Existing policies";
    case KEEP:
      return "Keep as is";
    default:
      return String(rowId);
  }
};

/** Lets the user add or remove which targets back up an already-created source. Removing a target --
 * even the last one -- only ever unassigns it (through RemoveTargetDialog, one at a time so each gets its
 * own Keep/Delete choice); it never deletes the source itself, which can have zero targets and keep
 * existing. Deleting the source is DeleteSourceDialog's own, separate action. */
function AssignReposDialog({ group, repos, onClose, onSaved }) {
  const original = useMemo(() => group.repos.map((r) => r.repoId), [group]);
  const [selected, setSelected] = useState(original);
  const [removeQueue, setRemoveQueue] = useState(null); // repoIds still to confirm removal of, one at a time
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(null);
  // Per-target policy choice: GENERATE, TARGET_DEFAULT, or (already-assigned only) KEEP. Explicit picks
  // only; effectiveChoice below supplies the default for anything not yet touched, so there's nothing to
  // migrate when a target moves between "added" and "already assigned" as selected changes.
  const [policyChoice, setPolicyChoiceState] = useState({});
  const setPolicyChoice = (id, value) => setPolicyChoiceState((p) => ({ ...p, [id]: value }));
  // A newly-added target defaults to GENERATE (there's no longer a "which peer to copy" question --
  // templates are the one deterministic answer); an already-assigned one defaults to KEEP, unchanged.
  const effectiveChoice = (id) => policyChoice[id] ?? (original.includes(id) ? KEEP : GENERATE);
  // Targets just added that turned out to have no snapshot schedule at all -- told to the user once
  // creation succeeds, dismissibly, rather than silently leaving them unprotected (see scheduleState).
  const [scheduleWarnings, setScheduleWarnings] = useState(null);

  const toggle = (id) => setSelected((sel) => (sel.includes(id) ? sel.filter((x) => x !== id) : [...sel, id]));

  const added = selected.filter((id) => !original.includes(id));
  const policyRows = [GENERATE, TARGET_DEFAULT, KEEP];

  const finish = async () => {
    setBusy(true);
    setError(null);
    try {
      await Promise.all(
        added.map(async (id) => {
          await createSource(id, { path: group.source.path, createSnapshot: false, policy: {} });
          if (effectiveChoice(id) === GENERATE) {
            await generateSTPolicy(group.source.path, id);
          }
        }),
      );

      // Already-assigned targets the user explicitly moved off KEEP.
      const reassigned = original.filter((id) => selected.includes(id) && effectiveChoice(id) !== KEEP);
      await Promise.all(
        reassigned.map(async (id) => {
          if (effectiveChoice(id) === TARGET_DEFAULT) {
            await removePolicy(group.source, id);
            return;
          }
          await generateSTPolicy(group.source.path, id);
        }),
      );

      const unscheduled = [];
      for (const id of added) {
        const effective = await resolveEffectivePolicy(group.source, id).catch(() => null);
        if (effective && scheduleState(effective.scheduling) === "unscheduled") {
          unscheduled.push(id);
        }
      }

      if (unscheduled.length > 0) {
        setBusy(false);
        setScheduleWarnings(unscheduled);
      } else {
        onSaved();
        onClose();
      }
    } catch (e) {
      setBusy(false);
      setError(errorMessage(e));
    }
  };

  const save = () => {
    const toRemove = original.filter((id) => !selected.includes(id));
    if (toRemove.length === 0) {
      finish();
    } else {
      setRemoveQueue(toRemove);
    }
  };

  if (removeQueue) {
    const id = removeQueue[0];
    const repoName = repoNameIn(repos, id);
    return (
      <RemoveTargetDialog
        key={id}
        source={group.source}
        repoId={id}
        repoName={repoName}
        onClose={() => setRemoveQueue(null)}
        onRemoved={() => {
          const rest = removeQueue.slice(1);
          if (rest.length === 0) {
            setRemoveQueue(null);
            finish();
          } else {
            setRemoveQueue(rest);
          }
        }}
      />
    );
  }

  if (scheduleWarnings) {
    return (
      <Modal
        show
        onHide={() => {
          onSaved();
          onClose();
        }}
      >
        <Modal.Header closeButton>
          <Modal.Title as="h2" className="fs-5">
            No snapshot schedule
          </Modal.Title>
        </Modal.Header>
        <Modal.Body>
          <p>
            {scheduleWarnings.length === 1 ? "This target has" : "These targets have"} no snapshot schedule configured
            -- nothing will back up automatically until one is set.
          </p>
          <div className="nx-stack">
            {scheduleWarnings.map((id) => {
              const name = repoNameIn(repos, id);
              return (
                <span key={id} className="nx-inline">
                  <strong>{name}</strong>
                  <FromLink
                    to={policyEditorURL(group.source, "scheduling", id)}
                    onClick={() => {
                      onSaved();
                      onClose();
                    }}
                  >
                    Set schedule
                  </FromLink>
                </span>
              );
            })}
          </div>
        </Modal.Body>
        <Modal.Footer>
          <Button
            variant="secondary"
            onClick={() => {
              onSaved();
              onClose();
            }}
          >
            Not now
          </Button>
        </Modal.Footer>
      </Modal>
    );
  }

  return (
    <Modal show onHide={onClose}>
      <Modal.Header closeButton>
        <Modal.Title as="h2" className="fs-5">
          Targets for {group.source.path}
        </Modal.Title>
      </Modal.Header>
      <Modal.Body>
        {error && (
          <Notice kind="error" onClose={() => setError(null)}>
            {error}
          </Notice>
        )}
        <div className="nx-stack">
          <div>
            <h3 className="fs-6">Targets</h3>
            <div className="nx-stack">
              {repos.map((r) => (
                <Form.Check
                  key={r.id}
                  id={"assign-repo-" + r.id}
                  label={
                    <span style={{ display: "flex", flexDirection: "column" }}>
                      <span>{repoLabel(r)}</span>
                      {r.description && <span className="nx-muted small">{r.description}</span>}
                    </span>
                  }
                  checked={selected.includes(r.id)}
                  onChange={() => toggle(r.id)}
                  data-testid={"assign-repo-check-" + r.id}
                />
              ))}
            </div>
          </div>
          {selected.length > 0 && (
            <div>
              <h3 className="fs-6">Policy</h3>
              <table className="table table-sm nx-table" data-testid="assign-policy-matrix">
                <thead>
                  <tr>
                    <th />
                    {selected.map((id) => (
                      <th key={id} className="text-center fw-normal">
                        {repoNameIn(repos, id)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {policyRows.map((rowId) => (
                    <tr key={rowLabel(rowId)}>
                      <td className="nx-muted small">{rowLabel(rowId)}</td>
                      {selected.map((colId) => {
                        // KEEP only means something for a target that already has a policy to keep.
                        if (rowId === KEEP && !original.includes(colId)) {
                          return <td key={colId} />;
                        }

                        return (
                          <td key={colId} className="text-center">
                            <Form.Check
                              type="radio"
                              name={"policy-col-" + colId}
                              checked={effectiveChoice(colId) === rowId}
                              onChange={() => setPolicyChoice(colId, rowId)}
                              data-testid={"assign-policy-" + colId + "-" + rowLabel(rowId)}
                            />
                          </td>
                        );
                      })}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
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
  const [verifying, setVerifying] = useState(null); // [{status, repoID}] offered the verify dialog, for the
  // one target whose own Verify button was clicked
  const [verifyBusy, setVerifyBusy] = useState(false);
  const [expanded, setExpanded] = useState(() => new Set());
  const [assigning, setAssigning] = useState(null); // the SourceGroup being edited
  const [deleting, setDeleting] = useState(null); // the SourceGroup being deleted entirely
  const [removingTarget, setRemovingTarget] = useState(null); // {source, repoId, repoName}, a sub-row's own Delete
  const base2 = !!prefs.bytesStringBase2;
  const navigate = useNavigate();

  const lastSnapshotIds = useMemo(
    () => (state.data?.sources ?? []).flatMap((g) => g.repos.map((r) => r.status?.lastSnapshot?.id)).filter(Boolean),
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
  // keyed by "source|repoId" -- the same source can back up to several independent targets, each with its
  // own verification history (see LatestVerificationOfSources), so a target's own row must never fall back
  // to a sibling target's record.
  const latestByTarget = useMemo(
    () => Object.fromEntries((srcVerif.data?.verifications ?? []).map((v) => [v.source + "|" + v.repoId, v])),
    [srcVerif.data],
  );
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

  const act = (promise, failure) =>
    promise.then(state.refresh).catch((e) => setMessage({ kind: "error", text: failure + errorMessage(e) }));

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
        setMessage({ kind: "error", text: "Not started on " + failed.join("; ") });
      }
    });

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
                <table className="nx-table" aria-label="snapshot sources" data-testid="snapshot-sources-table">
                  <thead>
                    <tr>
                      <th>Folder</th>
                      {showOwner && <th>Owner</th>}
                      <th>Targets</th>
                      <th className="end">Logical size</th>
                      <th>Last snapshot</th>
                      <th>Last verify</th>
                      <th className="end">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {groups.length === 0 && (
                      <tr>
                        <td colSpan={showOwner ? 7 : 6}>Nothing is backed up yet.</td>
                      </tr>
                    )}
                    {groups.map((g) => {
                      const id = sourceString(g.source);
                      const isExpanded = expanded.has(id);
                      const r = rollup(g.repos);
                      const sourceLastVerify = latestBySource[sourceString(g.source)];
                      return (
                        <React.Fragment key={id}>
                          <tr
                            className={"nx-clickable" + (isExpanded ? " selected" : "")}
                            onClick={() => toggleExpanded(id)}
                            data-testid="source-group-row"
                          >
                            <td>
                              <span className="nx-path">{g.source.path}</span>
                            </td>
                            {showOwner && <td>{ownerName(g.source)}</td>}
                            <td onClick={(e) => e.stopPropagation()}>
                              {g.repos.length === 0 ? (
                                <span className="nx-chip nx-chip-unset" title="No target assigned yet">
                                  unset
                                </span>
                              ) : (
                                g.repos.map((repo) => {
                                  const name = repoLabel(repo);
                                  const conn = repoDescriptions[repo.repoId];
                                  const hint = scheduleHint(repo.status);
                                  return (
                                    <span
                                      key={repo.repoId}
                                      className={"nx-chip nx-chip-" + chipKind(repo.status)}
                                      title={`${name}${conn ? " — " + conn : ""}\n${chipStatusDetail(repo.status)}${hint ? "\n" + hint : ""}`}
                                    >
                                      <span className="nx-chip-dot" aria-hidden="true" />
                                      {name}
                                      {hint && (
                                        <span className="nx-chip-hint" aria-hidden="true">
                                          {"⚠"}
                                        </span>
                                      )}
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
                            <td>
                              {!srcVerif.data ? (
                                <span className="nx-muted">{"—"}</span>
                              ) : !sourceLastVerify ? (
                                <span className="nx-muted">never</span>
                              ) : (
                                <DateTimeText
                                  value={sourceLastVerify.finishedAt}
                                  ago
                                  title={verifyTip(sourceLastVerify)}
                                />
                              )}
                            </td>
                            <td className="end" onClick={(e) => e.stopPropagation()}>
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
                                      g.repos.length > 1
                                        ? "Snapshot now on all " + g.repos.length + " targets"
                                        : "Snapshot now"
                                    }
                                    onClick={() => snapAllTargets(g)}
                                  >
                                    {g.repos.length > 1 ? "Snap all" : "Snap"}
                                  </Button>
                                )}
                                <Button
                                  as={Link}
                                  size="sm"
                                  variant="secondary"
                                  data-testid="view-history"
                                  to={historyUrl(g.source)}
                                >
                                  History
                                </Button>
                                <Button
                                  size="sm"
                                  variant="secondary"
                                  data-testid="edit-assignment"
                                  onClick={() => setAssigning(g)}
                                >
                                  Targets
                                </Button>
                                <Button
                                  size="sm"
                                  variant="danger"
                                  data-testid="delete-source"
                                  onClick={() => setDeleting(g)}
                                >
                                  Delete source
                                </Button>
                              </span>
                            </td>
                          </tr>
                          {isExpanded && (
                            <tr className="nx-expand-row">
                              <td colSpan={showOwner ? 7 : 6}>
                                <div className="nx-table-scroll">
                                  <table
                                    className="nx-table nx-table-compact nx-table-indent"
                                    aria-label={"repos for " + id}
                                  >
                                    <thead>
                                      <tr>
                                        <th>Target</th>
                                        <th className="end">Logical size</th>
                                        <th>Last snapshot</th>
                                        <th>Last verify</th>
                                        <th>Scheduled</th>
                                        <th className="end">Actions</th>
                                      </tr>
                                    </thead>
                                    <tbody>
                                      {g.repos.length === 0 && (
                                        <tr>
                                          <td colSpan={6} className="nx-muted">
                                            No targets assigned -- use Targets above to add one.
                                          </td>
                                        </tr>
                                      )}
                                      {g.repos.map((repo) => {
                                        const s = repo.status || {};
                                        const paused = s.status === "PAUSED";
                                        const sched = scheduleState(s.schedule);
                                        const checkedSinceUnchanged = !!(
                                          s.lastSnapshot &&
                                          s.lastRun &&
                                          s.lastRunUnchanged
                                        );
                                        // the latest verify this exact target has ever recorded for this source, whichever
                                        // snapshot it checked -- never a sibling target's (see latestByTarget above)
                                        const v = latestByTarget[sourceString(g.source) + "|" + repo.repoId];
                                        // this target's verify of its CURRENT snapshot specifically, already correctly
                                        // scoped since snapshot ids are unique per target (see loadVerifications above)
                                        const curVerif = verified[s.lastSnapshot?.id]?.latest;
                                        const autoVerifyOff =
                                          !s.schedule?.afterSnapshotVerify || s.schedule.afterSnapshotVerify === "off";
                                        const scheduledLabel = [
                                          sched === "scheduled" && "snap",
                                          !autoVerifyOff && "verify",
                                        ]
                                          .filter(Boolean)
                                          .join("+");
                                        const verifyInfo = !s.lastSnapshot
                                          ? null
                                          : curVerif
                                            ? curVerif.ok
                                              ? { date: curVerif, title: "Verified, no issues." }
                                              : {
                                                  date: curVerif,
                                                  badge: "error",
                                                  title: `The last verify, on this snapshot from ${formatLongDateTime(curVerif.finishedAt)}, found problems -- see Verify history.`,
                                                }
                                            : v
                                              ? !v.ok
                                                ? {
                                                    date: v,
                                                    badge: "error",
                                                    title: `The last verify, on the snapshot from ${formatLongDateTime(v.finishedAt)}, found problems -- see Verify history.`,
                                                  }
                                                : autoVerifyOff
                                                  ? {
                                                      date: v,
                                                      badge: "warning",
                                                      title: `Passed its last check on ${formatLongDateTime(v.finishedAt)}, but a newer snapshot has been taken since -- nothing will verify it automatically.`,
                                                    }
                                                  : {
                                                      date: v,
                                                      title: `A newer snapshot has been taken since the last check on ${formatLongDateTime(v.finishedAt)} -- an automatic verify is pending.`,
                                                    }
                                              : autoVerifyOff
                                                ? {
                                                    date: null,
                                                    badge: "warning",
                                                    title:
                                                      "Not verified, and no automatic verify is configured -- nothing will check this unless you run Verify by hand.",
                                                  }
                                                : {
                                                    date: null,
                                                    title:
                                                      "Not verified yet -- an automatic verify will run after the next check.",
                                                  };
                                        return (
                                          <tr
                                            key={repo.repoId}
                                            className="nx-clickable"
                                            onClick={() => navigate(historyUrl(g.source, repo.repoId))}
                                            data-testid="repo-status-row"
                                          >
                                            <td>{repoLabel(repo)}</td>
                                            <td className="end">
                                              {s.lastSnapshot ? (
                                                s.lastSnapshot.incomplete ? (
                                                  <span
                                                    className="nx-muted"
                                                    title={`This attempt didn't finish (${s.lastSnapshot.incomplete}) -- not a completed snapshot`}
                                                  >
                                                    <SizeText bytes={s.lastSnapshot.stats?.totalSize} /> (incomplete)
                                                  </span>
                                                ) : (
                                                  <SizeText bytes={s.lastSnapshot.stats?.totalSize} />
                                                )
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
                                                {!paused && !s.lastAttemptFailed && s.lastSnapshot?.incomplete && (
                                                  <StatusBadge
                                                    kind="error"
                                                    title={`Didn't finish (${s.lastSnapshot.incomplete})`}
                                                  >
                                                    incomplete
                                                  </StatusBadge>
                                                )}
                                                {!paused && s.lastAttemptFailed && (
                                                  <StatusBadge kind="error" title={s.lastAttemptError}>
                                                    failed
                                                  </StatusBadge>
                                                )}
                                                {!paused &&
                                                  !s.lastAttemptFailed &&
                                                  !s.lastSnapshot?.incomplete &&
                                                  s.deferredReason && (
                                                    <StatusBadge kind="warning" title={s.deferredReason}>
                                                      deferred
                                                    </StatusBadge>
                                                  )}
                                                {!paused &&
                                                  !s.lastAttemptFailed &&
                                                  !s.lastSnapshot?.incomplete &&
                                                  !s.deferredReason &&
                                                  s.overdue && <StatusBadge kind="error">overdue</StatusBadge>}
                                                {!paused &&
                                                  !s.lastAttemptFailed &&
                                                  !s.lastSnapshot?.incomplete &&
                                                  !s.deferredReason &&
                                                  !s.overdue &&
                                                  checkedSinceUnchanged && (
                                                    <StatusBadge
                                                      kind="ok"
                                                      title={`Checked ${formatLongDateTime(s.lastRun)} -- nothing had changed since`}
                                                    >
                                                      checked, unchanged
                                                    </StatusBadge>
                                                  )}
                                                {/* independent of the health badges above: whether anything runs on its own at
                                                    all, separate from whether the data itself is fine right now. */}
                                                {sched === "manual" && (
                                                  <span
                                                    className="nx-chip-hint"
                                                    title="Only snapshots when started by hand"
                                                  >
                                                    {"⚠"}
                                                  </span>
                                                )}
                                              </span>
                                            </td>
                                            <td>
                                              {!srcVerif.data || !verifyInfo ? (
                                                <span className="nx-muted">{"—"}</span>
                                              ) : !verifyInfo.date ? (
                                                <span className="nx-muted" title={verifyInfo.title}>
                                                  never
                                                </span>
                                              ) : (
                                                <span className="nx-inline">
                                                  <DateTimeText
                                                    value={verifyInfo.date.finishedAt}
                                                    ago
                                                    title={
                                                      verifyInfo.badge ? verifyTip(verifyInfo.date) : verifyInfo.title
                                                    }
                                                  />
                                                  {verifyInfo.badge && (
                                                    <FromLink
                                                      className="nx-icon-link"
                                                      to={historyUrl(g.source, repo.repoId)}
                                                      onClick={(e) => e.stopPropagation()}
                                                      title={verifyInfo.title}
                                                    >
                                                      <StatusBadge kind={verifyInfo.badge}>{"⚠"}</StatusBadge>
                                                    </FromLink>
                                                  )}
                                                </span>
                                              )}
                                            </td>
                                            <td>{scheduledLabel}</td>
                                            <td className="end">
                                              <SourceActions
                                                status={s}
                                                source={g.source}
                                                repoID={repo.repoId}
                                                repoName={repoLabel(repo)}
                                                base2={base2}
                                                onStart={(src, id) => act(startSnapshot(src, id), "Not started: ")}
                                                onCancel={(src, id) => act(cancelSnapshot(src, id), "Not cancelled: ")}
                                                onVerify={(status, repoID) => setVerifying([{ status, repoID }])}
                                                onDelete={(source, repoId, repoName) =>
                                                  setRemovingTarget({ source, repoId, repoName })
                                                }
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
