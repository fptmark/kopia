import React, { use, useEffect, useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import InputGroup from "react-bootstrap/InputGroup";
import Spinner from "react-bootstrap/Spinner";
import { Link, useLocation } from "react-router";
import { SetupRepository } from "../../components/SetupRepository";
import { AppContext } from "../../contexts/AppContext";
import { api, errorMessage } from "../api";
import { NextContext } from "../context";
import { copyText, formatAgo, formatCount, formatDateTime } from "../format";
import { failingChecks, loadHealth, runHealthCheck } from "../health";
import { useLoad } from "../hooks";
import { cancelTask, loadTaskLogs } from "../tasks";
import {
  loadContentStats,
  loadPendingDelete,
  loadRepoStatus,
  loadStorageUsage,
  refreshStorageUsage,
  repoFacts,
  setRepoDescription,
} from "../repository";
import { loadRepos, removeRepo, repoLabel, updateRepo, updateRepoStallTimeout } from "../repos";
import { templateURL } from "../templates";
import {
  AddTargetDialog,
  ConfirmDialog,
  CountText,
  ErrorState,
  Field,
  Loaded,
  Loading,
  LogView,
  Notice,
  NumberField,
  Page,
  Panel,
  SizeText,
  StatusBadge,
  TypedKeepDeleteDialog,
} from "../ui";

const MIN_STALL_TIMEOUT_SECONDS = 5;
const MAX_STALL_TIMEOUT_SECONDS = 600;

function ClipboardGlyph() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <rect x="8" y="2" width="8" height="4" rx="1" />
      <path d="M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2" />
    </svg>
  );
}

function ScanGlyph() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <ellipse cx="12" cy="5" rx="9" ry="3" />
      <path d="M3 5v14a9 3 0 0 0 18 0V5" />
      <path d="M3 12a9 3 0 0 0 18 0" />
    </svg>
  );
}

function CheckGlyph() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <polyline points="20 6 9 17 4 12" />
    </svg>
  );
}

function PencilGlyph() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M12 20h9" />
      <path d="M16.5 3.5a2.121 2.121 0 0 1 3 3L7 19l-4 1 1-4Z" />
    </svg>
  );
}

/** A target's display name, with an inline rename control -- the name is a persisted registry field
 * (never a stand-in for the repo's own, separate "description"), so this is the one place it's edited. */
function TargetName({ repo, onUpdated }) {
  const [renaming, setRenaming] = useState(false);
  const [draft, setDraft] = useState(repo.displayName);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(null);

  const start = (e) => {
    e.stopPropagation();
    setDraft(repo.displayName);
    setError(null);
    setRenaming(true);
  };

  const cancel = (e) => {
    e.stopPropagation();
    setRenaming(false);
  };

  const save = (e) => {
    e.stopPropagation();
    setBusy(true);
    setError(null);
    updateRepo(repo.id, draft)
      .then(() => {
        setRenaming(false);
        onUpdated();
      })
      .catch((e) => setError(errorMessage(e)))
      .finally(() => setBusy(false));
  };

  if (!renaming) {
    return (
      <div className="nx-row" style={{ alignItems: "center", gap: "0.35rem" }}>
        <span className="fw-semibold">{repo.displayName}</span>
        <Button
          variant="secondary"
          size="sm"
          className="nx-icon-btn"
          aria-label="Rename this target"
          title="Rename this target"
          onClick={start}
          data-testid="rename-target"
        >
          <PencilGlyph />
        </Button>
      </div>
    );
  }

  return (
    <div onClick={(e) => e.stopPropagation()}>
      <InputGroup size="sm" style={{ maxWidth: "20rem" }}>
        <Form.Control
          autoFocus
          value={draft}
          isInvalid={!draft}
          onChange={(e) => setDraft(e.target.value)}
          data-testid="rename-target-input"
        />
        <Button variant="primary" disabled={busy || !draft} onClick={save} data-testid="rename-target-save">
          Save
        </Button>
        <Button variant="secondary" onClick={cancel}>
          Cancel
        </Button>
      </InputGroup>
      {error && <div className="nx-muted small text-danger">{error}</div>}
    </div>
  );
}

/** Copies the CLI command for this repository straight to the clipboard -- no reveal, no CliCommand panel. */
function CliCopyButton({ command }) {
  const [copied, setCopied] = useState(false);

  const copy = () => {
    api
      .get("/api/v1/cli")
      .then((r) => copyText(`${r.data.executable || "kopia"} ${command}`.trim()))
      .catch(() => copyText(`kopia ${command}`.trim()))
      .finally(() => {
        setCopied(true);
        setTimeout(() => setCopied(false), 1500);
      });
  };

  return (
    <Button
      variant="secondary"
      size="sm"
      className="nx-icon-btn"
      aria-label="Copy the CLI command for this repository"
      title="Copy the CLI command for this repository"
      onClick={copy}
      data-testid="copy-cli"
    >
      {copied ? <CheckGlyph /> : <ClipboardGlyph />}
    </Button>
  );
}

/** ok/error/checking/unknown from the same health check the old Backup Health panel showed, plus the label
 * to go with it -- shared by the compact badge in the Status column and the detail below it once expanded,
 * so both always agree and only one poll (the caller's useLoad(loadHealth, ...)) backs them. */
function healthBadgeKind(status) {
  const s = status.state;
  const kind = status.deepRunning ? "running" : s === "ok" ? "ok" : s === "failing" ? "error" : "neutral";
  const label = status.deepRunning ? "checking…" : s === "ok" ? "ok" : s === "failing" ? "error" : "unknown";

  return { kind, label };
}

/** The health check's own detail: what's failing (if anything) and a way to run a full check now. Shown in
 * the Status column's own position in the expanded row below, instead of the floating popover this used to
 * be -- which, portaled to <body> for a Bootstrap Dropdown, had no reliable way to stay aligned under the
 * badge that opened it. */
function HealthDetail({ health, repoID }) {
  const [message, setMessage] = useState("");

  const status = health.data ?? {};
  const s = status.state;
  const failing = failingChecks(status);

  const run = () =>
    runHealthCheck(repoID)
      .then(() => {
        setMessage("Check started.");
        health.refresh();
      })
      .catch((e) => setMessage("Failed: " + errorMessage(e)));

  return (
    <div data-testid="repo-health-detail">
      <div className="fw-semibold">
        {s === "failing" ? "Problems found" : s === "ok" ? "Healthy" : "Not checked yet"}
      </div>
      {(s === "ok" || s === "failing") && status.since && (
        <div className="nx-muted nx-health-since">since {formatDateTime(status.since)}</div>
      )}
      {failing.length > 0 && (
        <ul className="nx-health-checks">
          {failing.map((c) => (
            <li key={c.name}>
              <strong>{c.name}</strong>
              <div className="nx-muted">{c.detail}</div>
            </li>
          ))}
        </ul>
      )}
      <div className="nx-row">
        <Button size="sm" variant="primary" disabled={status.deepRunning} onClick={run}>
          {status.deepRunning ? "Checking…" : "Run full check now"}
        </Button>
        {status.lastDeepRun && <span className="nx-muted small">full check {formatDateTime(status.lastDeepRun)}</span>}
      </div>
      {message && <div className="nx-muted small">{message}</div>}
    </div>
  );
}

function Initializing({ taskId }) {
  const [show, setShow] = useState(false);
  const logs = useLoad(() => loadTaskLogs(taskId), [taskId], { refreshMs: 3000, enabled: show });

  return (
    <Panel title="Connecting to the repository" actions={<Spinner animation="border" size="sm" />}>
      <div className="nx-row">
        <Button variant="secondary" onClick={() => setShow(!show)}>
          {show ? "Hide log" : "Show log"}
        </Button>
        <Button variant="danger" onClick={() => cancelTask(taskId)}>
          Cancel connection
        </Button>
      </div>
      {show && <Loaded state={logs}>{(l) => <LogView logs={l} />}</Loaded>}
    </Panel>
  );
}

/** One row of the Targets table, plus its own expand row -- everything the single-repo page used to show,
 * now scoped to repo.id so N of these can load and poll independently. */
function TargetRow({ repo, expanded, onToggle, onRemove, onDelete, removing, onUpdated }) {
  const shell = use(NextContext);
  const state = useLoad(() => loadRepoStatus(repo.id), [repo.id], { refreshMs: 3000 });
  // "Snapshot Size" is a synchronous read of the already-loaded content index, cheap enough to just show as
  // of page load -- no button, no poll.
  const stats = useLoad(() => loadContentStats(repo.id), [repo.id], {
    enabled: !!state.data?.connected && !state.data?.apiServerURL,
  });
  // "Disk Size" is a real blob-storage listing (slow), so it's cached and only ever recomputed on request
  // (the Rescan button). The only time this polls is while a scan it started is actually running, so the
  // page notices when a slow background scan finishes without the user needing to come back and click again.
  const [scanRunning, setScanRunning] = useState(false);
  const storageUsage = useLoad(() => loadStorageUsage(repo.id), [repo.id], {
    enabled: !!state.data?.connected && !state.data?.apiServerURL,
    refreshMs: scanRunning ? 3000 : 0,
  });
  useEffect(() => setScanRunning(!!storageUsage.data?.running), [storageUsage.data?.running]);
  // "Pending Deletes" is kopia's own figure, updated independently by its background maintenance/GC -- but
  // picking that up the moment it changes would need a push channel this app doesn't have, so it's just
  // re-read on page load and whenever Disk Size is (see rescanStorage below), not polled on its own.
  const pendingDelete = useLoad(() => loadPendingDelete(repo.id), [repo.id], {
    enabled: !!state.data?.connected && !state.data?.apiServerURL,
  });
  const health = useLoad(() => loadHealth(repo.id), [repo.id], { refreshMs: 5000 });
  const { kind: healthKind, label: healthLabel } = healthBadgeKind(health.data ?? {});
  const [description, setDescription] = useState(null);
  const [stallTimeoutDraft, setStallTimeoutDraft] = useState(null);
  const [stallTimeoutBusy, setStallTimeoutBusy] = useState(false);
  const [message, setMessage] = useState(null);
  const [busy, setBusy] = useState(false);

  const status = state.data;
  const shown = description ?? status?.description ?? "";

  const saveDescription = () => {
    setBusy(true);
    setRepoDescription(shown, repo.id)
      .then(() => {
        setMessage({ kind: "success", text: "Description saved." });
        setDescription(null);
        state.reload();
        shell.refreshRepo();
      })
      .catch((e) => setMessage({ kind: "error", text: "Not saved: " + errorMessage(e) }))
      .finally(() => setBusy(false));
  };

  // The field always shows a real, effective number -- repo.effectiveStallTimeoutSeconds, the storage-type
  // default when there's no explicit override -- never a blank/zero field, the same "show the real current
  // state, don't guess" choice this page already makes for the Description field above.
  const shownStallTimeout = stallTimeoutDraft ?? String(repo.effectiveStallTimeoutSeconds);
  const hasOverride = repo.stallTimeoutSeconds > 0;

  const saveStallTimeout = (seconds) => {
    setStallTimeoutBusy(true);
    updateRepoStallTimeout(repo.id, repo.displayName, seconds)
      .then(() => {
        setMessage({
          kind: "success",
          text: seconds === 0 ? "Back to the default for this storage type." : "Stall timeout saved.",
        });
        setStallTimeoutDraft(null);
        onUpdated();
      })
      .catch((e) => setMessage({ kind: "error", text: "Not saved: " + errorMessage(e) }))
      .finally(() => setStallTimeoutBusy(false));
  };

  const rescanStorage = () =>
    refreshStorageUsage(repo.id).then(() => {
      storageUsage.reload();
      pendingDelete.reload();
    });

  // "Size on disk" is a real blob-storage scan (slow, cached); never-scanned looks like a zero Go time.
  const neverScanned = !storageUsage.data?.computedAt || storageUsage.data.computedAt.startsWith("0001-01-01");
  const sizeOnDisk = neverScanned ? undefined : storageUsage.data?.totalBytes;
  // "Pending delete" is kopia's own number: real, verified garbage its last full maintenance run found in
  // storage, held back only by the safety-age window -- not something approximated here from two
  // separately-stale reads. Nothing to show until a full run has actually reported one.
  const pendingNeverRecorded =
    !pendingDelete.data?.computedAt || pendingDelete.data.computedAt.startsWith("0001-01-01");
  const pendingBytes = pendingNeverRecorded ? undefined : pendingDelete.data?.bytes;
  // What's left over once live content, content already marked deleted in the index but not yet reclaimed by
  // a blob rewrite (content-stats' own pendingDeletionBytes), and kopia's last-reported, maintenance-verified
  // pending-delete figure are all subtracted out. A real, positive remainder means storage holds bytes none
  // of those three explain -- genuinely stray/orphaned data, not just the ordinary lag between deleting a
  // snapshot and a later maintenance run physically reclaiming its blobs (that lag is exactly what
  // pendingDeletionBytes already accounts for). Negative values are just scan/report timing skew, not a
  // problem, so they're ignored.
  const unaccounted =
    sizeOnDisk !== undefined && stats.data && pendingBytes !== undefined
      ? sizeOnDisk - stats.data.totalBytes - (stats.data.pendingDeletionBytes ?? 0) - pendingBytes
      : 0;
  // 2%, not 1%: a live blob-listing broken down by prefix (2026-11-24) measured index (n/x*) and repodiag log
  // blob overhead -- real, benign bytes content-stats has no way to see -- at just over 1% of disk size on
  // this repository, so 1% was already flagging normal overhead as a problem on an ordinary day.
  const unaccountedSignificant = unaccounted > Math.max(1e9, sizeOnDisk * 0.02);

  const rescanTitle = "Rescan storage for the real size on disk (lists every blob -- can take a while)";
  // How stale each size is -- shown as plain text under the number itself, the same way for all three; no
  // hover, nothing hidden behind it.
  const diskAge = storageUsage.data?.running
    ? "scanning…"
    : neverScanned
      ? "not yet scanned"
      : formatAgo(storageUsage.data.computedAt);
  const snapshotAge = stats.data?.computedAt ? formatAgo(stats.data.computedAt) : "";
  const pendingAge = pendingNeverRecorded ? "no full run yet" : formatAgo(pendingDelete.data.computedAt);

  if (status === undefined) {
    return (
      <tr>
        <td colSpan={6}>{state.error ? <ErrorState error={state.error} onRetry={state.reload} /> : <Loading />}</td>
      </tr>
    );
  }

  if (status?.initTaskID) {
    return (
      <tr className="nx-expand-row">
        <td colSpan={6}>
          <Initializing taskId={status.initTaskID} />
        </td>
      </tr>
    );
  }

  if (!status?.connected) {
    return (
      <tr data-testid="repository-row">
        <td>
          <TargetName repo={repo} onUpdated={onUpdated} />
          <div className="nx-muted" style={{ fontSize: "0.82rem" }}>
            {repo.configFile}
          </div>
        </td>
        <td>
          <span className="nx-badge error" data-testid="repo-health-badge">
            not connected
          </span>
        </td>
        <td className="end" colSpan={3} />
        <td className="end" onClick={(e) => e.stopPropagation()}>
          <Button size="sm" variant="danger" data-testid="remove-target" disabled={removing} onClick={onRemove}>
            Remove
          </Button>
        </td>
      </tr>
    );
  }

  const s = status;

  return (
    <>
      {message && (
        <tr>
          <td colSpan={6}>
            <Notice kind={message.kind} onClose={() => setMessage(null)}>
              {message.text}
            </Notice>
          </td>
        </tr>
      )}
      <tr className={"nx-clickable" + (expanded ? " selected" : "")} onClick={onToggle} data-testid="repository-row">
        <td>
          <TargetName repo={repo} onUpdated={onUpdated} />
          <div className="nx-muted" style={{ fontSize: "0.82rem" }}>
            {s.apiServerURL || s.storageLocation || s.username + "@" + s.hostname}
          </div>
        </td>
        <td>
          <span className={"nx-badge " + healthKind} data-testid="repo-health-badge">
            {healthLabel}
          </span>
        </td>
        <td className="end">
          <div className="nx-row" style={{ justifyContent: "flex-end", gap: "0.35rem", flexWrap: "nowrap" }}>
            {unaccountedSignificant && (
              <StatusBadge
                kind="warning"
                title={
                  `${formatCount(unaccounted)} bytes on disk aren't explained by live content, ` +
                  "content already marked deleted but not yet reclaimed, or kopia's own " +
                  "last-reported pending delete figure -- possibly stray/orphaned data, or a " +
                  "stale Disk Size scan (rescan for a current figure)."
                }
                data-testid="storage-unaccounted"
              >
                !
              </StatusBadge>
            )}
            <SizeText bytes={sizeOnDisk} title={undefined} data-testid="size-on-disk" />
          </div>
          <div className="nx-muted" style={{ fontSize: "0.78rem" }}>
            {diskAge}
          </div>
        </td>
        <td className="end">
          <SizeText bytes={stats.data?.totalBytes} title={undefined} />
          <div className="nx-muted" style={{ fontSize: "0.78rem" }}>
            {snapshotAge}
          </div>
        </td>
        <td className="end">
          <SizeText bytes={pendingBytes} title={undefined} />
          <div className="nx-muted" style={{ fontSize: "0.78rem" }}>
            {pendingAge}
          </div>
        </td>
        <td className="end" onClick={(e) => e.stopPropagation()}>
          <div className="nx-actions-row">
            <Button
              variant="secondary"
              size="sm"
              className="nx-icon-btn"
              aria-label={rescanTitle}
              title={rescanTitle}
              disabled={storageUsage.data?.running || !status.connected || !!status.apiServerURL}
              onClick={rescanStorage}
              data-testid="rescan-storage"
            >
              {storageUsage.data?.running ? <Spinner animation="border" size="sm" /> : <ScanGlyph />}
            </Button>
            <CliCopyButton command="repository status" />
            <Button
              as={Link}
              size="sm"
              variant="secondary"
              to={templateURL("target", repo.id)}
              title="Settings and rules for every source on this target"
              data-testid="target-template"
            >
              Template
            </Button>
            <Button size="sm" variant="danger" data-testid="delete-target" disabled={removing} onClick={onDelete}>
              Delete
            </Button>
          </div>
        </td>
      </tr>
      {expanded && (
        <tr className="nx-expand-row">
          <td colSpan={6}>
            <div className="nx-expand-columns">
              <div>
                {s.readonly && <Notice kind="warning">The repository is read-only.</Notice>}
                <Field label="Description" error={!shown ? "A description is required." : undefined}>
                  {(id) => (
                    <InputGroup style={{ maxWidth: "36rem" }}>
                      <Form.Control
                        id={id}
                        value={shown}
                        isInvalid={!shown}
                        onChange={(e) => setDescription(e.target.value)}
                      />
                      <Button
                        variant="primary"
                        data-testid="update-description"
                        disabled={busy || !shown || shown === s.description}
                        onClick={saveDescription}
                      >
                        Update description
                      </Button>
                    </InputGroup>
                  )}
                </Field>
                <Field
                  label="Quit a task if storage stops responding for"
                  help={
                    hasOverride
                      ? "Applies to Snapshot, Verify and Maintenance tasks against this target. Custom value, " +
                        "overriding the default for its storage type."
                      : `Applies to Snapshot, Verify and Maintenance tasks against this target. This is the default ` +
                        `for ${repo.storageType || "this storage type"} -- edit it to set a custom value for just ` +
                        `this target.`
                  }
                >
                  {(id) => (
                    <InputGroup size="sm" style={{ maxWidth: "20rem" }}>
                      <NumberField
                        id={id}
                        size="sm"
                        min={MIN_STALL_TIMEOUT_SECONDS}
                        max={MAX_STALL_TIMEOUT_SECONDS}
                        style={{ width: "6rem" }}
                        value={shownStallTimeout}
                        onChange={(n) => setStallTimeoutDraft(String(n))}
                        data-testid="stall-timeout-input"
                      />
                      <InputGroup.Text>seconds</InputGroup.Text>
                      <Button
                        variant="primary"
                        data-testid="stall-timeout-save"
                        disabled={
                          stallTimeoutBusy ||
                          Number(shownStallTimeout) === repo.effectiveStallTimeoutSeconds ||
                          !Number(shownStallTimeout)
                        }
                        onClick={() => saveStallTimeout(Number(shownStallTimeout))}
                      >
                        Save
                      </Button>
                      {hasOverride && (
                        <Button
                          variant="secondary"
                          data-testid="stall-timeout-reset"
                          disabled={stallTimeoutBusy}
                          onClick={() => saveStallTimeout(0)}
                        >
                          Use default
                        </Button>
                      )}
                    </InputGroup>
                  )}
                </Field>
                <table className="nx-table nx-table-compact" aria-label="repository details">
                  <thead>
                    <tr>
                      <th>Setting</th>
                      <th>Value</th>
                    </tr>
                  </thead>
                  <tbody>
                    {repoFacts(s).map(([k, v]) => (
                      <tr key={k}>
                        <td>{k}</td>
                        <td>
                          <span className={k === "Config file" ? "nx-path" : undefined}>{v}</span>
                        </td>
                      </tr>
                    ))}
                    {stats.data && (
                      <>
                        <tr>
                          <td>Logical size</td>
                          <td>
                            <SizeText bytes={stats.data.logicalBytes} />
                          </td>
                        </tr>
                        <tr>
                          <td>Content blobs</td>
                          <td>
                            <CountText n={stats.data.contentCount} />
                          </td>
                        </tr>
                      </>
                    )}
                  </tbody>
                </table>
              </div>
              <div>
                <HealthDetail health={health} repoID={repo.id} />
              </div>
            </div>
          </td>
        </tr>
      )}
    </>
  );
}

/** Deleting (or just unregistering) an entire target -- distinct from a source's own per-target Remove
 * (RemoveTargetDialog in Snapshots.jsx), which only ever affects one source. Every source backed up to
 * this target is affected, so typing the target's own name is required before either choice enables,
 * same pattern as that dialog. Only offered for a connected target (see TargetRow) -- deleting its data
 * needs a live storage connection, so a disconnected target keeps the plain unregister-only Remove. */
function DeleteRepoDialog({ repo, onClose, onRemoved }) {
  const name = repoLabel(repo);

  return (
    <TypedKeepDeleteDialog
      title={`Delete ${name}`}
      confirmName={name}
      onClose={onClose}
      keepLabel="Keep data"
      deleteLabel="Delete all data"
      nameTestId="confirm-delete-repo-name"
      keepTestId="delete-repo-keep"
      deleteTestId="delete-repo-data"
      onKeep={() => removeRepo(repo.id, false).then(onRemoved)}
      onDelete={() => removeRepo(repo.id, true).then(onRemoved)}
    >
      Unregisters {name} from this server. Every source assigned to it stops backing up here. Keep what has already been
      stored there, or delete all of it outright -- this immediately deletes every source's data in {name}, not just
      one, and can't be undone.
    </TypedKeepDeleteDialog>
  );
}

export function Repository() {
  const shell = use(NextContext);
  const location = useLocation();
  const repos = useLoad(loadRepos, [], { refreshMs: 10000 });
  const [expandedId, setExpandedId] = useState(() =>
    // a link from the Tasks page (a health check row's error is too long to show there in full) opens the
    // default repository already expanded to its health detail, via ?health=1
    new URLSearchParams(location.search).get("health") === "1" ? "default" : null,
  );
  const [message, setMessage] = useState(null);
  const [adding, setAdding] = useState(false);
  const [removeTarget, setRemoveTarget] = useState(null);
  const [removeBusy, setRemoveBusy] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState(null);

  const confirmRemove = () => {
    setRemoveBusy(true);
    removeRepo(removeTarget.id)
      .then(() => {
        setRemoveTarget(null);
        repos.reload();
        shell.refreshRepo();
      })
      .catch((e) => setMessage({ kind: "error", text: "Not removed: " + errorMessage(e) }))
      .finally(() => setRemoveBusy(false));
  };

  // the old setup wizard calls this when it has connected -- only reachable with an empty registry, since
  // every other target is added through the Add Target dialog above instead
  const appContext = {
    repoDescription: "",
    repositoryUpdated: (connected) => {
      shell.refreshRepo();
      window.location.replace(connected ? "/snapshots" : "/repo");
    },
    repositoryDescriptionUpdated: () => shell.refreshRepo(),
  };

  return (
    <Page
      title="Targets"
      actions={
        <Button variant="primary" size="sm" data-testid="add-target" onClick={() => setAdding(true)}>
          Add Target
        </Button>
      }
    >
      {message && (
        <Notice kind={message.kind} onClose={() => setMessage(null)}>
          {message.text}
        </Notice>
      )}
      <Loaded state={repos}>
        {(list) =>
          list.length === 0 ? (
            <AppContext value={appContext}>
              <SetupRepository />
            </AppContext>
          ) : (
            <div className="nx-table-scroll">
              <table className="nx-table" data-testid="repository-table">
                <thead>
                  <tr>
                    <th>Target</th>
                    <th style={{ width: "1%" }}>Status</th>
                    <th className="end" style={{ width: "1%" }}>
                      Disk Size
                    </th>
                    <th className="end" style={{ width: "1%" }}>
                      Snapshot Size
                    </th>
                    <th className="end" style={{ width: "1%" }}>
                      Pending Deletes
                    </th>
                    <th className="end" style={{ width: "1%" }}>
                      Actions
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {list.map((repo) => (
                    <TargetRow
                      key={repo.id}
                      repo={repo}
                      expanded={expandedId === repo.id}
                      onToggle={() => setExpandedId((id) => (id === repo.id ? null : repo.id))}
                      onRemove={() => setRemoveTarget(repo)}
                      onDelete={() => setDeleteTarget(repo)}
                      removing={removeBusy && removeTarget?.id === repo.id}
                      onUpdated={() => {
                        repos.reload();
                        shell.refreshRepo();
                      }}
                    />
                  ))}
                </tbody>
              </table>
            </div>
          )
        }
      </Loaded>

      <AddTargetDialog
        show={adding}
        onClose={() => setAdding(false)}
        onAdded={() => {
          repos.reload();
          shell.refreshRepo();
        }}
      />

      <ConfirmDialog
        show={!!removeTarget}
        title="Remove this target?"
        confirmLabel="Remove"
        danger
        busy={removeBusy}
        onCancel={() => setRemoveTarget(null)}
        onConfirm={confirmRemove}
      >
        Unregisters {removeTarget && repoLabel(removeTarget)} from this server. Nothing stored is deleted.
      </ConfirmDialog>

      {deleteTarget && (
        <DeleteRepoDialog
          repo={deleteTarget}
          onClose={() => setDeleteTarget(null)}
          onRemoved={() => {
            setDeleteTarget(null);
            repos.reload();
            shell.refreshRepo();
          }}
        />
      )}
    </Page>
  );
}
