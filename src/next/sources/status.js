import { formatLongDateTime, formatPercent } from "../format";
import { scheduleState } from "../policy/scheduleState";

/** What a finished verification covered, for the Last verify column's hover. */
export function verifyTip(v) {
  return v.mode === "new" ? "New data" : v.mode === "sample" ? formatPercent(v.percent) + " of all files" : "All files";
}

/** The worst/latest across every repo a source is assigned to: a plain precedence, not the full healthState
 * design -- good enough for a collapsed row that expands to the real per-repo detail on click. Status
 * itself is no longer rolled up into a separate text badge here -- the per-target chips (chipKind below)
 * already carry it, one per target, so a single aggregate would only duplicate or conflict with them. */
export function rollup(repos) {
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
export function chipKind(s) {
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

export function chipStatusDetail(s) {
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
export function scheduleHint(s) {
  switch (scheduleState(s?.schedule)) {
    case "manual":
      return "Manual — only snapshots when started by hand";
    case "unscheduled":
      return "No snapshot schedule set — nothing runs automatically";
    default:
      return null;
  }
}

/**
 * Why a target's verify may need attention, or null. verif is the latest verification this target recorded; attempt
 * is its latest verify task when that one did not succeed (a verify canceled before it read everything records no
 * verification, so only the task knows). A verify that found problems and one that never finished both count; a
 * success after either clears it.
 */
export function verifyProblem(verif, attempt) {
  const attemptNewer =
    attempt && (!verif || new Date(attempt.finishedAt).getTime() - new Date(verif.finishedAt).getTime() > 5000);
  if (attemptNewer) {
    const when = formatLongDateTime(attempt.finishedAt);
    if (attempt.status === "CANCELED") {
      return (
        `The last verify, on ${when}, was canceled before it finished` +
        (attempt.cancelReason ? ` (${attempt.cancelReason})` : "") +
        " -- see Tasks."
      );
    }
    return `The last verify, on ${when}, failed` + (attempt.error ? ` (${attempt.error})` : "") + " -- see Tasks.";
  }
  if (verif && !verif.ok) {
    return `The last verify, on ${formatLongDateTime(verif.finishedAt)}, found problems -- see Verify history.`;
  }
  return null;
}
