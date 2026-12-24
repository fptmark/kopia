import { api } from "./api";
import { formatPercent, formatSpan } from "./format";

export { shortTaskError, taskDescription, taskErrorHint } from "../utils/taskutil";

export const TASK_PAGE_SIZE = 100;
export const TASK_STATUSES = ["Running", "Success", "Failed", "Canceled"];

/** Query parameters asking the server for the tasks that match the filters. Kind/Source/Repo are shared by
 * History and Future (see CommonTaskFilters in pages/Tasks.jsx); Status/Search/From/To are History-only. */
export function taskQuery({ status, kind, search, from, to, source, repoId }) {
  const q = { limit: TASK_PAGE_SIZE };
  if (status && status !== "All") {
    q.status = status.toUpperCase();
  }
  if (kind && kind !== "All") {
    q.kind = kind;
  }
  if (search) {
    q.q = search;
  }
  if (from) {
    q.from = new Date(from + "T00:00:00").toISOString();
  }
  if (to) {
    q.to = new Date(to + "T23:59:59.999").toISOString();
  }
  if (source && source !== "All") {
    q.source = source;
  }
  if (repoId && repoId !== "All") {
    q.repoId = repoId;
  }
  return q;
}

export function loadTasks(filters, before) {
  const params = taskQuery(filters);
  if (before) {
    params.before = before;
  }
  return api.get("/api/v1/tasks", { params }).then((r) => r.data);
}

/** Same as loadTasks, but across every repo at once (multi-repo Stage 6) instead of just the legacy one --
 * each returned task's own repoId says which repo it ran against. */
export function loadTasksAll(filters, before) {
  const params = taskQuery(filters);
  if (before) {
    params.before = before;
  }
  return api.get("/api/v1/tasks-all", { params }).then((r) => r.data);
}

/** The next scheduled snapshots and verifies across every source, soonest first, limited to "Show" many
 * and to any Kind/Source/Repo filters -- reuses taskQuery's own params, just with its own limit instead of
 * TASK_PAGE_SIZE and no status/search/from/to (Future has none of those). */
export function loadUpcomingTasks(filters, limit) {
  const q = taskQuery(filters || {});
  q.limit = limit;
  return api.get("/api/v1/tasks/upcoming", { params: q }).then((r) => r.data);
}

export function loadTask(id) {
  return api.get("/api/v1/tasks/" + encodeURIComponent(id)).then((r) => r.data);
}

export function loadTaskErrors(id) {
  return api.get("/api/v1/tasks/" + encodeURIComponent(id) + "/errors").then((r) => r.data);
}

export function loadTaskLogs(id) {
  return api.get("/api/v1/tasks/" + encodeURIComponent(id) + "/logs").then((r) => r.data.logs || []);
}

/** Verifications accepted but waiting for the one ahead on their target (one runs at a time per target); they have
 * no task yet. [{repoId, snapshotId, mode, percent, userName, host, path, snapshotTime, queuedAt, waitingFor?}] */
export const loadQueuedVerifies = () => api.get("/api/v1/verifies/queued").then((r) => r.data.queued ?? []);

/** Takes a waiting verification out of the line. */
export const cancelQueuedVerify = (q) =>
  api.post("/api/v1/verifies/queued/cancel", {
    repoId: q.repoId,
    snapshotId: q.snapshotId,
    mode: q.mode,
    percent: q.percent,
  });

/** What a verification checks, in the words the Tasks list uses for a verify task. */
export function verifyModeText(mode, percent) {
  if (mode === "new") {
    return "data it added";
  }
  return mode === "sample" ? `${formatPercent(percent)} of files` : "every file";
}

export function cancelTask(id) {
  return api.post("/api/v1/tasks/" + encodeURIComponent(id) + "/cancel", {});
}

/** The states a task is in, as the server names them: the only place these words are written in the UI. */
export const TaskStatus = Object.freeze({
  RUNNING: "RUNNING",
  CANCELING: "CANCELING",
  SUCCESS: "SUCCESS",
  FAILED: "FAILED",
  CANCELED: "CANCELED",
});

export const isRunning = (t) => t.status === TaskStatus.RUNNING;
export const isSuccess = (t) => t.status === TaskStatus.SUCCESS;
/** A failed task that says why. */
export const failedWithMessage = (t) => t.status === TaskStatus.FAILED && !!t.errorMessage;

const SNAPSHOT_SOURCE_RE = /^([^@]*)@([^:]*):(.+) at \d{4}-\d{2}-\d{2}T\S+$/;
const VERIFY_SOURCE_RE = /^Verify snapshot of (.+) from \d{4}-\d{2}-\d{2} \d{2}:\d{2} \(.+\)$/;

/**
 * The source a Snapshot or per-snapshot Verify task is tied to, parsed out of its description -- the
 * server doesn't carry it separately. null for a task that isn't about one source (Maintenance,
 * Repository, a repo-wide "Backup health check" Verify). A Verify's description only has the path, not
 * who it belongs to, so its source comes back with host and userName left out.
 */
export function taskSource(t) {
  const d = t.description || "";
  if (t.kind === "Snapshot") {
    const m = SNAPSHOT_SOURCE_RE.exec(d);
    return m ? { userName: m[1], host: m[2], path: m[3] } : null;
  }
  if (t.kind === "Verify") {
    const m = VERIFY_SOURCE_RE.exec(d);
    return m ? { path: m[1] } : null;
  }
  return null;
}

export const HEALTH_CHECK_DESCRIPTION = "Backup health check (problem found)";

const SOURCE_COUNTER_RE = /^Source: ([^@]*)@([^:]*):(.+)$/;

/**
 * The sources a "Backup health check" task's failing checks named, read from its Source: ... counters --
 * unlike Snapshot/per-snapshot Verify, this task's own description has no source in it at all (it's
 * repo-wide), so the server flags it with a counter per affected source instead (see verifier.go:finish).
 */
export function healthCheckSources(t) {
  return Object.keys(t.counters || {})
    .map((k) => SOURCE_COUNTER_RE.exec(k))
    .filter(Boolean)
    .map((m) => ({ userName: m[1], host: m[2], path: m[3] }));
}

/**
 * Collapses adjacent "problem found" health-check tasks that share the same error into one row, so a
 * staleness failure that keeps re-reporting every quick tick shows as one ongoing problem (first seen,
 * how many times) instead of flooding the list with near-identical rows. Tasks not separated by real work
 * are "adjacent"; a recurrence after a gap stays its own row, which is correct -- it's news, not noise.
 * Every health-check row (grouped or not) is flagged healthCheckGroup so the Kind/Src columns can treat it
 * specially; groupCount > 1 is what actually triggers the "N collapsed" caption.
 */
export function groupHealthCheckRuns(tasks) {
  const out = [];

  for (const t of tasks) {
    const isHealthCheck = t.kind === "Verify" && t.description === HEALTH_CHECK_DESCRIPTION;
    const prev = out[out.length - 1];

    if (isHealthCheck && prev?.healthCheckGroup && prev.errorMessage === t.errorMessage && prev.repoId === t.repoId) {
      prev.groupCount += 1;
      prev.firstStartTime = t.startTime; // tasks arrive newest-first: the last one merged in is the oldest
      continue;
    }

    out.push(isHealthCheck ? { ...t, healthCheckGroup: true, groupCount: 1, firstStartTime: t.startTime } : t);
  }

  return out;
}

/**
 * "What" once Kind, Src and Started already say the rest: the verify mode, why an automatic verify ran, or
 * the maintenance/repository trigger -- empty when Kind alone says it all, e.g. a plain Snapshot.
 */
export function taskWhat(t) {
  const d = t.description || "";
  switch (t.kind) {
    case "Snapshot":
      return t.counters?.["No changes"] ? "no changes" : "";
    case "Verify": {
      const m = /^Verify snapshot of .+ from .+ \((.+)\)$/.exec(d);
      return m ? m[1] : d;
    }
    case "Maintenance": {
      // "Periodic maintenance (quick|full)" going forward; bare "Periodic maintenance" is what older,
      // already-persisted task-history rows still say (the cycle label was added later).
      const m = /^Periodic maintenance \((.+)\)$/.exec(d);
      return m ? m[1] : d === "Periodic maintenance" ? "periodic" : d;
    }
    case "Repository":
      return d === "Open" ? "server start" : d === "Connect" ? "connect" : d;
    default:
      return d;
  }
}

/** How long a task ran (or has been running), in words. */
export function taskDuration(t, now = Date.now()) {
  const end = t.endTime ? new Date(t.endTime).getTime() : now;
  return formatSpan(Math.max(0, end - new Date(t.startTime).getTime()));
}

/** How far a running Verify task has gotten, 0-100, or null while the total isn't known yet. */
export function verifyTaskPercent(t) {
  const files = t.counters?.["Files checked"]?.value ?? 0;
  const total = t.counters?.["Total files"]?.value;
  return total ? Math.min(100, Math.floor((files * 100) / total)) : null;
}

/** The kind of badge and the words for a task's status. */
export function taskStatus(t) {
  const d = taskDuration(t);
  switch (t.status) {
    case TaskStatus.RUNNING:
      return { kind: "running", text: "Running for " + d };
    case TaskStatus.CANCELING:
      return { kind: "warning", text: "Canceling" };
    case TaskStatus.SUCCESS:
      return t.failedFiles > 0
        ? { kind: "warning", text: "Finished in " + d }
        : { kind: "ok", text: "Finished in " + d };
    case TaskStatus.FAILED:
      return { kind: "error", text: "Failed after " + d };
    case TaskStatus.CANCELED:
      return t.cancelReason
        ? { kind: "warning", text: "Aborted — " + t.cancelReason }
        : { kind: "neutral", text: "Canceled after " + d };
    default:
      return { kind: "neutral", text: t.status };
  }
}
