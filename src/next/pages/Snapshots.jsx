import React, { use, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import Spinner from "react-bootstrap/Spinner";
import { Link } from "react-router";
import { SnapshotFrequency } from "../../components/SnapshotFrequency";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { policyEditorURL } from "../../utils/policyutil";
import { errorMessage } from "../api";
import { formatLongDateTime } from "../format";
import { useLoad } from "../hooks";
import {
  cancelSnapshot,
  failedSummary,
  historyUrl,
  loadSources,
  ownerName,
  sourceString,
  sourceQueryStringParams,
  startSnapshot,
  syncRepository,
  uploadProgress,
} from "../snapshots";
import {
  DataTable,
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

function SourceActions({ row, onStart, onCancel, onVerify, verifyRunning, base2 }) {
  switch (row.status) {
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
          <span className="nx-num" title={row.upload?.directory}>
            {uploadProgress(row.upload, base2)}
          </span>
          {row.currentTask && <FromLink to={"/tasks/" + row.currentTask}>Details</FromLink>}
          <Button size="sm" variant="secondary" onClick={() => onCancel(row.source)}>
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
            to={policyEditorURL(row.source)}
            data-testid="edit-policy"
          >
            Policy
          </Button>
          {row.lastSnapshot && (
            <Button
              size="sm"
              variant="secondary"
              data-testid="verify-source"
              title={verifyRunning ? "A verify is already running for this source" : "Read back this source's latest snapshot to confirm it's intact"}
              disabled={verifyRunning}
              onClick={() => onVerify(row)}
            >
              Verify
            </Button>
          )}
          <Button size="sm" variant="secondary" data-testid="snapshot-now" onClick={() => onStart(row.source)}>
            Snapshot now
          </Button>
        </span>
      );
  }
}

export function Snapshots() {
  const prefs = use(UIPreferencesContext);
  const state = useLoad(loadSources, [], { refreshMs: 3000 });
  const [owner, setOwner] = useState(prefs.defaultSnapshotViewAll ? ALL : LOCAL);
  const [failures, setFailures] = useState(null);
  const [message, setMessage] = useState(null);
  const [syncing, setSyncing] = useState(false);
  const [verifying, setVerifying] = useState(null); // the row being offered the verify dialog
  const [verifyBusy, setVerifyBusy] = useState(false);
  const base2 = !!prefs.bytesStringBase2;

  const lastSnapshotIds = useMemo(
    () => (state.data?.sources ?? []).map((r) => r.lastSnapshot?.id).filter(Boolean),
    [state.data],
  );
  // each source's own latest verification, keyed by its last snapshot's id -- the same data and the same
  // groupVerifications shape the History page's VerifiedCell already reads.
  const verif = useLoad(() => loadVerifications(lastSnapshotIds), [lastSnapshotIds.join(",")], {
    enabled: lastSnapshotIds.length > 0,
    refreshMs: 5000,
  });
  const verified = useMemo(() => groupVerifications(verif.data), [verif.data]);

  const sourceStrings = useMemo(() => (state.data?.sources ?? []).map((r) => sourceString(r.source)), [state.data]);
  // each source's own latest verification regardless of which snapshot it checked -- what the Last verify
  // column shows; "running" above is about the current snapshot specifically (it only gates the Verify button).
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
          const rows = d.sources.filter((r) => owner === ALL || ownerName(r.source) === local);
          const showOwner = d.multiUser && owner === ALL;

          const columns = [
            {
              id: "path",
              header: "Folder",
              accessor: (r) => r.source.path,
              cell: (r) => (
                <Link
                  to={"/snapshots/single-source?" + sourceQueryStringParams(r.source)}
                  title="Show the snapshots of this folder"
                >
                  <span className="nx-path">{r.source.path}</span> {"›"}
                </Link>
              ),
            },
            ...(showOwner ? [{ id: "owner", header: "Owner", accessor: (r) => ownerName(r.source) }] : []),
            {
              id: "size",
              header: () => <span title="Before dedup and compression">Logical size</span>,
              align: "end",
              accessor: (r) => r.lastSnapshot?.stats?.totalSize ?? -1,
              cell: (r) =>
                r.lastSnapshot ? (
                  <>
                    <SizeText bytes={r.lastSnapshot.stats?.totalSize} />
                    <FailedBadge summ={failedSummary(r)} onOpen={setFailures} />
                  </>
                ) : (
                  <span className="nx-muted">{"—"}</span>
                ),
            },
            {
              id: "last",
              header: "Last snapshot",
              accessor: (r) => r.lastSnapshot?.startTime ?? "",
              cell: (r) => {
                const t = r.lastSnapshot?.startTime;
                const paused = r.status === "PAUSED";
                // IgnoreIdenticalSnapshots can finish a run without saving a manifest: lastSnapshot then still
                // shows the last time anything actually changed (correct), but alone looks like backups
                // stopped. lastRun moves on every successful attempt, saved or not -- including the one that
                // just saved the current lastSnapshot -- so only lastRunUnchanged (not a timestamp compare)
                // tells us this lastRun belongs to a later, separate attempt that found nothing to back up.
                const checkedSinceUnchanged = !!(t && r.lastRun && r.lastRunUnchanged);
                return (
                  <span className="nx-inline">
                    {t ? <DateTimeText value={t} ago /> : <span className="nx-muted">none yet</span>}
                    {paused && <StatusBadge kind="warning">paused</StatusBadge>}
                    {!paused && r.deferredReason && (
                      <StatusBadge kind="warning" title={r.deferredReason}>
                        deferred
                      </StatusBadge>
                    )}
                    {!paused && r.overdue && <StatusBadge kind="error">overdue</StatusBadge>}
                    {!paused && !r.overdue && checkedSinceUnchanged && (
                      <StatusBadge
                        kind="ok"
                        title={`Checked ${formatLongDateTime(r.lastRun)} -- nothing had changed since`}
                      >
                        checked, unchanged
                      </StatusBadge>
                    )}
                  </span>
                );
              },
            },
            {
              id: "lastVerify",
              header: "Last verify",
              accessor: (r) => latestBySource[sourceString(r.source)]?.finishedAt ?? "",
              cell: (r) => {
                // not loaded yet is not the same as loaded and found nothing -- don't say "never" too early
                if (srcVerif.loading && !srcVerif.data) {
                  return <span className="nx-muted">{"—"}</span>;
                }
                const v = latestBySource[sourceString(r.source)];
                if (!v) {
                  return <span className="nx-muted">never</span>;
                }
                // the source may have taken a newer snapshot since this ran -- that's expected whenever
                // verifies run less often than snapshots, not a problem: this verify was against whatever
                // was the latest snapshot when it ran. Shown as informational (ok), not a warning.
                const supersededSince = r.lastSnapshot && v.snapshotId !== r.lastSnapshot.id;
                return (
                  <span className="nx-inline">
                    <DateTimeText value={v.finishedAt} ago title={verifyTip(v)} />
                    {supersededSince && (
                      <FromLink
                        to={historyUrl(r.source)}
                        title={`Checked the snapshot that was then latest, from ${formatLongDateTime(v.finishedAt)} -- a newer snapshot has been taken since`}
                      >
                        <StatusBadge kind="ok">{"★"}</StatusBadge>
                      </FromLink>
                    )}
                  </span>
                );
              },
            },
            {
              id: "actions",
              header: "",
              align: "end",
              cell: (r) => (
                <SourceActions
                  row={r}
                  base2={base2}
                  onStart={(s) => act(startSnapshot(s), "Not started: ")}
                  onCancel={(s) => act(cancelSnapshot(s), "Not cancelled: ")}
                  onVerify={setVerifying}
                  verifyRunning={(verified[r.lastSnapshot?.id]?.running?.length ?? 0) > 0}
                />
              ),
            },
          ];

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
                  <SnapshotFrequency sources={d.sources} onSaved={state.refresh} />
                </Toolbar.Group>
              </Toolbar>
              <DataTable
                label="snapshot sources"
                data={rows}
                columns={columns}
                getRowId={(r) => sourceString(r.source)}
                initialSort={{ id: "path", desc: false }}
                emptyText="Nothing is backed up yet."
              />
            </>
          );
        }}
      </Loaded>
      {failures && <FailedFilesDialog summ={failures} onClose={() => setFailures(null)} />}
      {verifying && (
        <VerifyDialog count={1} busy={verifyBusy} onStart={startVerify} onCancel={() => setVerifying(null)} />
      )}
    </Page>
  );
}
