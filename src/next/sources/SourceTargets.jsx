import React, { use } from "react";
import Button from "react-bootstrap/Button";
import { useNavigate } from "react-router";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { policyEditorURL } from "../../utils/policyutil";
import { formatLongDateTime } from "../format";
import { scheduleState, scheduleText } from "../policy/scheduleState";
import { repoLabel } from "../repos";
import { cancelSnapshot, historyUrl, sourceString, startSnapshot, uploadProgress } from "../snapshots";
import { Busy, ChipHint, ChipNote, DataTable, DateTimeText, FromLink, Muted, SizeText, StatusBadge } from "../ui";
import { scheduleHint, verifyProblem, verifyTip } from "./status";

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
          <Busy variant="secondary" data-testid="snapshot-pending" /> Pending
        </span>
      );
    case "UPLOADING":
      return (
        <span className="nx-inline" data-testid="snapshot-uploading">
          <Busy variant="primary" />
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
          <Button
            as={FromLink}
            size="sm"
            variant="secondary"
            to={historyUrl(source, repoID)}
            data-testid="target-history"
            onClick={(e) => e.stopPropagation()}
          >
            History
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

/** The targets of one source, shown under its row: each target's own size, last snapshot, verify, schedule and
 * actions. */
export function SourceTargets({
  group: g,
  srcVerif,
  verified,
  latestByTarget,
  attemptByTarget = {},
  act,
  setVerifying,
  setRemovingTarget,
}) {
  const id = sourceString(g.source);
  const navigate = useNavigate();
  const base2 = !!use(UIPreferencesContext).bytesStringBase2;
  const rows = g.repos.map((repo) => {
    const s = repo.status || {};
    const paused = s.status === "PAUSED";
    const sched = scheduleState(s.schedule);
    const checkedSinceUnchanged = !!(s.lastSnapshot && s.lastRun && s.lastRunUnchanged);
    // the latest verify this exact target has ever recorded for this source, whichever
    // snapshot it checked -- never a sibling target's (see latestByTarget above)
    const v = latestByTarget[sourceString(g.source) + "|" + repo.repoId];
    // this target's verify of its CURRENT snapshot specifically, already correctly
    // scoped since snapshot ids are unique per target (see loadVerifications above)
    const curVerif = verified[s.lastSnapshot?.id]?.latest;
    const autoVerifyOff = !s.schedule?.afterSnapshotVerify || s.schedule.afterSnapshotVerify === "off";
    const scheduledLabel = [scheduleText(s.schedule), !autoVerifyOff && "verify"].filter(Boolean).join(" + ");
    // problems (a triangle, may need attention) and notes (an asterisk, just worth knowing) -- see verifyProblem
    const key = sourceString(g.source) + "|" + repo.repoId;
    const problem = verifyProblem(v, attemptByTarget[key]);
    const baseInfo = !s.lastSnapshot
      ? null
      : curVerif
        ? curVerif.ok
          ? { date: curVerif, title: "Verified, no issues." }
          : {
              date: curVerif,
              badge: "problem",
              title: `The last verify, on this snapshot from ${formatLongDateTime(curVerif.finishedAt)}, found problems -- see Verify history.`,
            }
        : v
          ? !v.ok
            ? {
                date: v,
                badge: "problem",
                title: `The last verify, on the snapshot from ${formatLongDateTime(v.finishedAt)}, found problems -- see Verify history.`,
              }
            : autoVerifyOff
              ? {
                  date: v,
                  badge: "note",
                  title: `Passed its last check on ${formatLongDateTime(v.finishedAt)}, but a newer snapshot has been taken since -- nothing will verify it automatically.`,
                }
              : {
                  date: v,
                  title: `A newer snapshot has been taken since the last check on ${formatLongDateTime(v.finishedAt)} -- an automatic verify is pending.`,
                }
          : autoVerifyOff
            ? {
                date: null,
                badge: "note",
                title:
                  "Not verified, and no automatic verify is configured -- nothing will check this unless you run Verify by hand.",
              }
            : {
                date: null,
                title: "Not verified yet -- an automatic verify will run after the next check.",
              };

    const verifyInfo =
      baseInfo && problem
        ? { ...baseInfo, date: baseInfo.date ?? v ?? null, badge: "problem", title: problem }
        : baseInfo;

    return { repo, s, paused, sched, checkedSinceUnchanged, scheduledLabel, verifyInfo };
  });

  const columns = [
    { id: "target", header: "Target", cell: ({ repo }) => repoLabel(repo) },
    {
      id: "size",
      header: "Logical size",
      align: "end",
      cell: ({ s }) => (
        <>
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
            <Muted />
          )}
        </>
      ),
    },
    {
      id: "last",
      header: "Last snapshot",
      cell: ({ s, paused, checkedSinceUnchanged }) => (
        <>
          <span className="nx-inline">
            {s.lastSnapshot ? <DateTimeText value={s.lastSnapshot.startTime} ago /> : <Muted>none yet</Muted>}
            {paused && <StatusBadge kind="warning">paused</StatusBadge>}
            {!paused && !s.lastAttemptFailed && s.lastSnapshot?.incomplete && (
              <StatusBadge kind="error" title={`Didn't finish (${s.lastSnapshot.incomplete})`}>
                incomplete
              </StatusBadge>
            )}
            {!paused && s.lastAttemptFailed && (
              <StatusBadge kind="error" title={s.lastAttemptError}>
                failed
              </StatusBadge>
            )}
            {!paused && !s.lastAttemptFailed && !s.lastSnapshot?.incomplete && s.deferredReason && (
              <StatusBadge kind="warning" title={s.deferredReason}>
                deferred
              </StatusBadge>
            )}
            {!paused && !s.lastAttemptFailed && !s.lastSnapshot?.incomplete && !s.deferredReason && s.overdue && (
              <StatusBadge kind="error">overdue</StatusBadge>
            )}
            {!paused &&
              !s.lastAttemptFailed &&
              !s.lastSnapshot?.incomplete &&
              !s.deferredReason &&
              !s.overdue &&
              checkedSinceUnchanged && (
                <StatusBadge kind="ok" title={`Checked ${formatLongDateTime(s.lastRun)} -- nothing had changed since`}>
                  checked, unchanged
                </StatusBadge>
              )}
            {/* independent of the health badges above: whether anything runs on its own at all,
                separate from whether the data itself is fine right now. */}
            {scheduleHint(s) && <ChipNote title={scheduleHint(s)} />}
          </span>
        </>
      ),
    },
    {
      id: "verify",
      header: "Last verify",
      cell: ({ repo, verifyInfo }) => (
        <>
          {!srcVerif.data || !verifyInfo ? (
            <Muted />
          ) : (
            <span className="nx-inline">
              {verifyInfo.date ? (
                <DateTimeText
                  value={verifyInfo.date.finishedAt}
                  ago
                  title={verifyInfo.badge ? verifyTip(verifyInfo.date) : verifyInfo.title}
                />
              ) : (
                <span className="nx-muted" title={verifyInfo.title}>
                  never
                </span>
              )}
              {verifyInfo.badge === "problem" && (
                <FromLink
                  className="nx-icon-link"
                  to={historyUrl(g.source, repo.repoId)}
                  onClick={(e) => e.stopPropagation()}
                  title={verifyInfo.title}
                >
                  <ChipHint />
                </FromLink>
              )}
              {verifyInfo.badge === "note" && <ChipNote title={verifyInfo.title} />}
            </span>
          )}
        </>
      ),
    },
    { id: "scheduled", header: "Scheduled", cell: ({ scheduledLabel }) => scheduledLabel },
    {
      id: "actions",
      header: "Actions",
      align: "end",
      cell: ({ repo, s }) => (
        <SourceActions
          status={s}
          source={g.source}
          repoID={repo.repoId}
          repoName={repoLabel(repo)}
          base2={base2}
          onStart={(src, id) => act(() => startSnapshot(src, id), "Not started")}
          onCancel={(src, id) => act(() => cancelSnapshot(src, id), "Not cancelled")}
          onVerify={(status, repoID) => setVerifying([{ status, repoID }])}
          onDelete={(source, repoId, repoName) => setRemovingTarget({ source, repoId, repoName })}
          verifyRunning={(verified[s.lastSnapshot?.id]?.running?.length ?? 0) > 0}
        />
      ),
    },
  ];

  return (
    <DataTable
      label={"repos for " + id}
      data={rows}
      columns={columns}
      getRowId={(row) => row.repo.repoId}
      paged={false}
      compact
      indent
      rowProps={({ repo }) => ({
        className: "nx-clickable",
        onClick: () => navigate(historyUrl(g.source, repo.repoId)),
        "data-testid": "repo-status-row",
      })}
      emptyText="No targets assigned -- use Targets above to add one."
    />
  );
}
