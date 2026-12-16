import React, { useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import Modal from "react-bootstrap/Modal";
import OverlayTrigger from "react-bootstrap/OverlayTrigger";
import Tooltip from "react-bootstrap/Tooltip";
import { errorMessage } from "../api";
import { dismissChecks, loadHealthAcrossRepos, otherFailingChecks, runHealthCheck } from "../health";
import { useLoad } from "../hooks";
import { historyUrl, sourcePathFromString, startSnapshot } from "../snapshots";
import { dismissVerifications, groupVerifications, loadVerifications, verifySnapshots } from "../verification";
import { DateTimeText, StatusBadge } from "./Cells";
import { ExclusionDriftList } from "./ExclusionDrift";
import { Notice } from "./Feedback";
import { FromLink } from "./FromLink";
import { TIP_DELAY, VerifyFailuresDialog, VerifyProgress } from "./Verification";

const SHOWN_COLLAPSED = 2;

// "new" is its own bucket; sample and full share one, matching how the server tracks the latest of each.
const sameBucket = (a, b) => (a === "new") === (b === "new");

function FailRow({ item, running, onVerify, onDetails, onClear, verifying }) {
  const path = sourcePathFromString(item.source);
  const inFlight = running.find((r) => sameBucket(r.mode, item.mode));

  return (
    <div className="nx-fail-row" data-testid="verify-banner-row">
      <div className="nx-fail-left">
        <span className="nx-fail-src" title={path}>
          {path}
        </span>
        <DateTimeText value={item.finishedAt} />
        <OverlayTrigger placement="top" delay={TIP_DELAY} overlay={<Tooltip>{item.detail}</Tooltip>}>
          <span>
            <StatusBadge kind="error">{item.badge}</StatusBadge>
          </span>
        </OverlayTrigger>
      </div>
      <div className="nx-fail-actions">
        {inFlight ? (
          <VerifyProgress r={inFlight} />
        ) : (
          <Button variant="danger" size="sm" disabled={verifying} onClick={() => onVerify(item)}>
            {verifying ? "Starting…" : "Verify"}
          </Button>
        )}
        <Button variant="secondary" size="sm" onClick={() => onDetails(item)}>
          Details
        </Button>
        <button
          type="button"
          className="btn btn-sm nx-icon-btn"
          title="Clear this failure"
          aria-label="Clear this failure"
          onClick={() => onClear([item.id])}
        >
          &times;
        </button>
      </div>
    </div>
  );
}

/** The redesigned part of the banner: one row per failing snapshot, each with its own Verify, Details and
 * clear, a header Clear all, and a "Show N more" for anything past the first two. Legacy-repo-only for now:
 * items always comes from HealthBanner's "default" result, since loadVerifications/dismissVerifications/
 * verifySnapshots here aren't given a repoID to group by -- a second target's own failing verifications
 * don't reach this list yet (OtherChecks, below, covers every target). */
function SnapshotFailures({ items, onCleared }) {
  const [expanded, setExpanded] = useState(false);
  const [error, setError] = useState("");
  const [details, setDetails] = useState(null);
  const [startingIds, setStartingIds] = useState(() => new Set());

  const snapshotIds = useMemo(() => [...new Set(items.map((it) => it.snapshotId))], [items]);
  const running = useLoad(() => loadVerifications(snapshotIds), [snapshotIds.join(",")], {
    enabled: snapshotIds.length > 0,
    refreshMs: 4000,
  });
  const bySnapshot = useMemo(() => groupVerifications(running.data), [running.data]);

  const visible = expanded ? items : items.slice(0, SHOWN_COLLAPSED);
  const hidden = items.length - visible.length;

  const verify = (item) => {
    setError("");
    setStartingIds((s) => new Set(s).add(item.id));
    verifySnapshots([item.snapshotId], item.mode, item.mode === "sample" ? item.percent : 100)
      .then(() => running.reload())
      .catch((e) => setError("Not started: " + errorMessage(e)))
      .finally(() =>
        setStartingIds((s) => {
          const n = new Set(s);
          n.delete(item.id);
          return n;
        }),
      );
  };

  const clear = (ids) => {
    setError("");
    dismissVerifications(ids)
      .then(() => onCleared())
      .catch((e) => setError("Not cleared: " + errorMessage(e)));
  };

  return (
    <>
      <div className="nx-row">
        <strong>
          {items.length === 1 ? "1 snapshot failed verification" : `${items.length} snapshots failed verification`}
        </strong>
        <Button variant="secondary" size="sm" className="nx-end" onClick={() => clear(items.map((it) => it.id))}>
          Clear all
        </Button>
      </div>
      <div className="nx-fail-list">
        {visible.map((it) => (
          <FailRow
            key={it.id}
            item={it}
            running={bySnapshot[it.snapshotId]?.running ?? []}
            verifying={startingIds.has(it.id)}
            onVerify={verify}
            onDetails={setDetails}
            onClear={clear}
          />
        ))}
      </div>
      {items.length > SHOWN_COLLAPSED && (
        <div className="nx-row">
          <Button variant="secondary" size="sm" onClick={() => setExpanded((e) => !e)}>
            {expanded ? "Show fewer" : `Show ${hidden} more`}
          </Button>
        </div>
      )}
      {error && <span className="text-danger">{error}</span>}
      {details && <VerifyFailuresDialog verification={details} onClose={() => setDetails(null)} />}
    </>
  );
}

// CHECK_ICON gives each check a small glyph; anything not listed falls back to a plain warning mark.
const CHECK_ICON = {
  "Snapshots are recent": "⏱",
  "Snapshots finish without error": "✕",
};

/** The action a check's row offers: either a client-side route (to) or something to run (run). Checks tied
 * to exactly one source get a direct, specific action; more than one source falls back to a plain link to
 * the Sources page rather than guessing which one to act on. The two repo-wide checks (readable, restore
 * spot check) have no single source at all, so their action re-runs the full health check. */
function actionFor(check, { onRun }) {
  switch (check.name) {
    case "Snapshots are recent":
    case "Snapshots finish without error":
      return check.sources?.length === 1
        ? { label: "Snapshot now", run: () => startSnapshot(check.sources[0], check.repoID) }
        : { label: "View sources", to: "/snapshots" };
    case "Snapshots skip no unexpected files":
      return check.sources?.length === 1
        ? { label: "Review files", to: historyUrl(check.sources[0], check.repoID) }
        : { label: "View sources", to: "/snapshots" };
    case "Exclusion rules match the policies":
      return { label: "Open Backup Rules", to: "/exclusions" };
    default:
      return { label: "Run full check", run: onRun };
  }
}

// splitDetail breaks a check's detail string back into its per-item lines (the server joins them with
// "; ", see exclusionDriftSummary/checkFreshness/checkFailedFiles) and, within each line, splits off the
// leading "path: " or "global: " label the server always puts first -- so CheckDetailsDialog can show the
// label and message as two visually distinct parts instead of one run-on sentence.
function splitDetail(detail) {
  return detail.split("; ").map((line) => {
    const i = line.indexOf(": ");
    return i === -1 ? { label: null, message: line } : { label: line.slice(0, i), message: line.slice(i + 2) };
  });
}

function CheckDetailsDialog({ check, onClose }) {
  return (
    <Modal show onHide={onClose} size="lg" scrollable>
      <Modal.Header closeButton>
        <Modal.Title as="h2" className="fs-5">
          {check.name}
        </Modal.Title>
      </Modal.Header>
      <Modal.Body data-testid="check-details">
        {check.exclusionDrift?.length > 0 ? (
          <ExclusionDriftList drift={check.exclusionDrift} />
        ) : (
          <ul className="small">
            {splitDetail(check.detail).map((item, i) => (
              // eslint-disable-next-line @eslint-react/no-array-index-key -- lines carry no stable identity of their own
              <li key={i}>
                {item.label && <strong>{item.label}: </strong>}
                {item.message}
              </li>
            ))}
          </ul>
        )}
      </Modal.Body>
    </Modal>
  );
}

function CheckRow({ check, onCleared }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [showDetails, setShowDetails] = useState(false);

  const dismiss = () => {
    setError("");
    dismissChecks([check.name], check.repoID)
      .then(onCleared)
      .catch((e) => setError("Not dismissed: " + errorMessage(e)));
  };

  const action = actionFor(check, {
    onRun: () => {
      setBusy(true);
      runHealthCheck(check.repoID)
        .catch((e) => setError("Not started: " + errorMessage(e)))
        .finally(() => setBusy(false));
    },
  });

  return (
    <div className="nx-fail-row" data-testid="check-banner-row">
      <div className="nx-check-left">
        <span aria-hidden="true">{CHECK_ICON[check.name] ?? "⚠"}</span>
        <span className="nx-fail-src" title={check.detail}>
          {check.repoName ? `${check.repoName}: ` : ""}
          {check.detail}
        </span>
        {error && <span className="text-danger">{error}</span>}
      </div>
      <div className="nx-fail-actions">
        {action.to ? (
          <Button as={FromLink} variant="secondary" size="sm" to={action.to}>
            {action.label}
          </Button>
        ) : (
          <Button variant="secondary" size="sm" disabled={busy} onClick={action.run}>
            {busy ? "Starting…" : action.label}
          </Button>
        )}
        <Button variant="secondary" size="sm" onClick={() => setShowDetails(true)}>
          Details
        </Button>
        <button
          type="button"
          className="btn btn-sm nx-icon-btn"
          title="Dismiss until this changes"
          aria-label="Dismiss until this changes"
          onClick={dismiss}
        >
          &times;
        </button>
      </div>
      {showDetails && <CheckDetailsDialog check={check} onClose={() => setShowDetails(false)} />}
    </div>
  );
}

/** The checks with no single snapshot to verify (staleness, failed files, exclusion drift, the two
 * repo-wide checks): one row each, its own action and dismiss, a header "Dismiss all". */
function OtherChecks({ checks, onCleared }) {
  const [error, setError] = useState("");

  // Grouped by repo: each target has its own dismissed-check state server-side (see verifier.go), so
  // dismissing "every check shown here" is really one dismissChecks call per target involved.
  const dismissAll = () => {
    setError("");
    const byRepo = new Map();
    for (const c of checks) {
      byRepo.set(c.repoID, [...(byRepo.get(c.repoID) ?? []), c.name]);
    }
    Promise.all([...byRepo].map(([repoID, names]) => dismissChecks(names, repoID)))
      .then(onCleared)
      .catch((e) => setError("Not dismissed: " + errorMessage(e)));
  };

  return (
    <>
      <div className="nx-row">
        <strong>{checks.length === 1 ? "1 issue needs attention" : `${checks.length} issues need attention`}</strong>
        <Button variant="secondary" size="sm" className="nx-end" onClick={dismissAll}>
          Dismiss all
        </Button>
      </div>
      <div className="nx-fail-list">
        {checks.map((c) => (
          <CheckRow key={c.repoID + "/" + c.name} check={c} onCleared={onCleared} />
        ))}
      </div>
      {error && <span className="text-danger">{error}</span>}
    </>
  );
}

/**
 * A red banner shown on every page while a backup health check fails against any connected target, not just
 * the legacy/default one -- a problem with a second or third target (e.g. a Snapshot failing against an S3
 * copy of a source that backs up fine to its other targets) is otherwise invisible, since verify/status is
 * itself scoped to one repo at a time (see loadHealthAcrossRepos). One row per failing snapshot (Verify,
 * Details and a clear act on that snapshot alone -- still the legacy repo only, see SnapshotFailures), a
 * header Clear all, and a "Show N more" past the first two; below that (both can show at once) OtherChecks --
 * one row per failing check with no snapshot of its own (staleness, failed files, exclusion drift, the two
 * repo-wide checks, Snapshots finish without error), each tagged with its target's name, with its own action
 * and dismiss. Never in the way: no status, no banner.
 */
export function HealthBanner() {
  const state = useLoad(loadHealthAcrossRepos, [], { refreshMs: 60000 });
  const results = state.data;

  if (!results) {
    return null;
  }

  // Dismiss/clear and the Verify button act on the legacy repo's own stored ids, so the one-snapshot-at-a-
  // time failure list stays scoped there for now -- see SnapshotFailures' own doc comment.
  const legacy = results.find((r) => r.repo.id === "default");
  const items = legacy?.status.failingSnapshots ?? [];

  const others = results.flatMap((r) =>
    otherFailingChecks(r.status).map((c) => ({ ...c, repoID: r.repo.id, repoName: r.repo.displayName })),
  );

  if (items.length === 0 && others.length === 0) {
    return null;
  }

  return (
    <Notice kind="error" data-testid="verify-banner">
      {items.length > 0 && <SnapshotFailures items={items} onCleared={() => state.reload()} />}
      {others.length > 0 && <OtherChecks checks={others} onCleared={() => state.reload()} />}
    </Notice>
  );
}
