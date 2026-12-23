import React, { useMemo, useState } from "react";
import { formatCount } from "../format";
import Button from "react-bootstrap/Button";
import { Link } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { errorMessage } from "../api";
import { loadHealth } from "../health";
import { POLL, useAction, useDebounced, useLoad, useNotice } from "../hooks";
import { useRepoNames } from "../repos";
import { historyUrl, lastPathSegment, loadAllSources, sourceString } from "../snapshots";
import {
  cancelQueuedVerify,
  cancelTask,
  failedWithMessage,
  groupHealthCheckRuns,
  healthCheckSources,
  isRunning,
  isSuccess,
  loadQueuedVerifies,
  loadTaskErrors,
  loadTasksAll,
  loadUpcomingTasks,
  shortTaskError,
  TASK_STATUSES,
  TaskStatus,
  taskDescription,
  taskSource,
  taskStatus,
  taskWhat,
  verifyModeText,
  verifyTaskPercent,
} from "../tasks";
import {
  Chip,
  DataTable,
  DateTimeText,
  EmptyState,
  FailedFilesDialog,
  Loaded,
  Muted,
  NoticeBar,
  Page,
  Panel,
  ProgressBit,
  SearchBox,
  Select,
  StatusBadge,
  TabNav,
  TaskErrorDialog,
  TextInput,
  Toolbar,
} from "../ui";

/** The status of a task: its badge, a running Verify's progress bar, and, for one that failed or skipped
 * files, the button that explains it. */
function StatusCell({ task, onDetails, onCancel }) {
  const s =
    task.healthCheckGroup && task.groupCount > 1 && task.status === TaskStatus.FAILED
      ? { kind: "error", text: "Failing · ongoing" }
      : taskStatus(task);
  const hasError = failedWithMessage(task);
  const skipped = task.failedFiles > 0;
  const verifying = isRunning(task) && task.kind === "Verify";

  return (
    <span className="nx-inline">
      <StatusBadge kind={s.kind}>{s.text}</StatusBadge>
      {verifying && (
        <span className="nx-inline" data-testid="task-verify-progress">
          <ProgressBit percent={verifyTaskPercent(task)} ariaLabel="Verification progress" />
          <span className="nx-muted small">{task.progressInfo}</span>
        </span>
      )}
      {(hasError || skipped) && (
        <Button
          size="sm"
          variant="secondary"
          data-testid="task-status-button"
          aria-label={hasError ? "Show the error" : "Show the files that failed"}
          title={
            hasError
              ? shortTaskError(task.errorMessage)
              : `${formatCount(task.failedFiles)} files could not be backed up`
          }
          onClick={() => onDetails(task)}
        >
          {hasError ? "Why" : `${formatCount(task.failedFiles)} failed`}
        </Button>
      )}
      {isRunning(task) && (
        <Button size="sm" variant="secondary" onClick={() => onCancel(task)}>
          Stop
        </Button>
      )}
    </span>
  );
}

/**
 * Fills in a Verify task's host/userName (its description has only the path) by matching the current
 * Sources list, and says whether the source is still listed there -- not, for a deleted source, even
 * though its history is still reachable. null when the task isn't tied to one source.
 */
function resolveTaskSource(task, sources) {
  const parsed = taskSource(task);
  if (!parsed) {
    return null;
  }
  const known = sources.find((r) => r.source.path === parsed.path && (!parsed.host || r.source.host === parsed.host));
  if (known) {
    return { source: known.source, listed: true };
  }
  // a Snapshot task always knows its own full source, even once that source is deleted
  return parsed.host ? { source: parsed, listed: false } : { source: null, listed: false, path: parsed.path };
}

/** A source as a small chip labeled with its last path segment, hover for the full path -- the one visual
 * shared by every page that shows a source (History's SrcCell, Future's Source column). */
function SourceChip({ source, to, title, ...rest }) {
  return (
    <Chip to={to} title={title} {...rest}>
      {lastPathSegment(source.path)}
    </Chip>
  );
}

/** The source a task is tied to, as a small chip labeled with its last path segment; hover for the full
 * path. Unresolved (deleted source, or a Verify whose host/userName can't be matched) renders as "?". */
function SrcCell({ task, sources }) {
  const r = resolveTaskSource(task, sources);
  if (!r) {
    const hcSources = task.healthCheckGroup ? healthCheckSources(task) : [];
    if (hcSources.length === 0) {
      return <Muted />;
    }
    return (
      <span className="nx-inline">
        {hcSources.map((src) => (
          <SourceChip key={sourceString(src)} source={src} to={historyUrl(src)} title={"Open " + src.path} />
        ))}
      </span>
    );
  }
  if (!r.source) {
    return (
      <Chip kind="unresolved" title={`${r.path} — not currently listed on Sources`}>
        ?
      </Chip>
    );
  }
  if (!r.listed) {
    return (
      <Chip
        kind="unresolved"
        to={historyUrl(r.source)}
        title={`${r.source.path} — no longer listed on Sources (deleted)`}
      >
        ?
      </Chip>
    );
  }
  return <SourceChip source={r.source} to={historyUrl(r.source)} title={"Open " + r.source.path} />;
}

/**
 * Verifications waiting for their turn. A target runs one verify at a time, so a second one sits in line and has
 * no task until it starts; this is the only place it shows. Nothing is rendered when none are waiting.
 */
function WaitingVerifies({ repoName, notice }) {
  const state = useLoad(loadQueuedVerifies, [], { refreshMs: POLL.live });
  const { busy, run } = useAction(notice);
  const queued = state.data ?? [];

  if (queued.length === 0) {
    return null;
  }

  const columns = [
    {
      id: "queued",
      header: "Waiting since",
      accessor: (q) => q.queuedAt,
      cell: (q) => <DateTimeText value={q.queuedAt} />,
    },
    {
      id: "status",
      header: "Status",
      cell: (q) => (
        <span className="nx-inline">
          <StatusBadge kind="neutral">Waiting</StatusBadge>
          <Button
            size="sm"
            variant="secondary"
            disabled={busy}
            data-testid="cancel-queued-verify"
            onClick={() => run(() => cancelQueuedVerify(q), { fail: "Not canceled", then: state.reload })}
          >
            Cancel
          </Button>
        </span>
      ),
    },
    {
      id: "target",
      header: "Target",
      accessor: (q) => repoName(q.repoId),
      cell: (q) => repoName(q.repoId),
    },
    {
      id: "src",
      header: "Src",
      accessor: (q) => q.path,
      cell: (q) => <SourceChip source={q} to={historyUrl(q)} title={"Open " + q.path} />,
    },
    {
      id: "what",
      header: "What",
      cell: (q) => (
        <span>
          Verify snapshot of {q.path} from <DateTimeText value={q.snapshotTime} /> ({verifyModeText(q.mode, q.percent)})
          {q.waitingFor && <span className="nx-muted"> · waiting for the verify of {q.waitingFor}</span>}
        </span>
      ),
    },
  ];

  return (
    <Panel title="Waiting verifies" note="A target runs one verify at a time. These start when the one ahead finishes.">
      <div data-testid="waiting-verifies">
        <DataTable
          label="waiting verifies"
          data={queued}
          columns={columns}
          getRowId={(q) => q.repoId + "/" + q.snapshotId + "/" + q.mode + "/" + q.percent}
          initialSort={{ id: "queued", desc: false }}
          paged={false}
          compact
        />
      </div>
    </Panel>
  );
}

const UPCOMING_LIMITS = [10, 25, 50, 100];
const TASK_KINDS = ["Snapshot", "Verify"];

/**
 * The Kind/Source/Target filter row shared verbatim by History and Future -- same options, same order,
 * same "All" sentinel -- so the two tabs feel like one component wherever the underlying data lets them.
 * History additionally has Status/From/To/Search; Future has nothing further at all.
 */
function CommonTaskFilters({ kind, onKind, kinds, source, onSource, sources, repoId, onRepoId, repos }) {
  return (
    <>
      <Select size="sm" aria-label="Kind" value={kind} onChange={(v) => onKind(v)}>
        <option value="All">Any kind</option>
        {kinds.map((k) => (
          <option key={k} value={k}>
            {k}
          </option>
        ))}
      </Select>
      <Select size="sm" aria-label="Source" value={source} onChange={(v) => onSource(v)}>
        <option value="All">Any source</option>
        {sources.map((s) => (
          <option key={sourceString(s.source)} value={sourceString(s.source)}>
            {s.source.path}
          </option>
        ))}
      </Select>
      <Select size="sm" aria-label="Target" value={repoId} onChange={(v) => onRepoId(v)}>
        <option value="All">Any target</option>
        {repos.map((r) => (
          <option key={r.id} value={r.id}>
            {r.displayName}
          </option>
        ))}
      </Select>
    </>
  );
}

/** What's scheduled next across every source, soonest first; "Show" picks how many to ask the server for. */
function FutureTasks({ sources, repos, repoName }) {
  const [limit, setLimit] = useState(UPCOMING_LIMITS[0]);
  const [kind, setKind] = useState("All");
  const [source, setSource] = useState("All");
  const [repoId, setRepoId] = useState("All");
  const filters = useMemo(() => ({ kind, source, repoId }), [kind, source, repoId]);

  const state = useLoad(() => loadUpcomingTasks(filters, limit), [filters, limit], { refreshMs: POLL.slow });
  const tasks = state.data?.tasks ?? [];

  const columns = [
    {
      id: "time",
      header: "Scheduled for",
      accessor: (t) => t.time,
      cell: (t) => <DateTimeText value={t.time} />,
    },
    { id: "kind", header: "Kind", accessor: (t) => t.kind },
    {
      id: "target",
      header: "Target",
      accessor: (t) => repoName(t.repoId),
      cell: (t) => (t.repoId ? repoName(t.repoId) : <Muted />),
    },
    {
      id: "source",
      header: "Source",
      accessor: (t) => sourceString(t.source),
      cell: (t) => (
        <SourceChip
          source={t.source}
          to={policyEditorURL(t.source)}
          title={"Open " + t.source.path}
          data-testid="future-task-source"
        />
      ),
    },
  ];

  const filtering = kind !== "All" || source !== "All" || repoId !== "All";

  return (
    <>
      <Toolbar>
        <Toolbar.Group label="Filter" grow>
          <CommonTaskFilters
            kind={kind}
            onKind={setKind}
            kinds={TASK_KINDS}
            source={source}
            onSource={setSource}
            sources={sources}
            repoId={repoId}
            onRepoId={setRepoId}
            repos={repos}
          />
        </Toolbar.Group>
        <Toolbar.Group label="Show">
          <Select
            size="sm"
            aria-label="How many upcoming tasks to show"
            value={limit}
            onChange={(v) => setLimit(Number(v))}
          >
            {UPCOMING_LIMITS.map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </Select>
        </Toolbar.Group>
      </Toolbar>
      <Loaded state={state}>
        {() =>
          tasks.length === 0 ? (
            <EmptyState>
              {filtering
                ? "Nothing scheduled matches the filters."
                : "Nothing is scheduled: every source is manual, or has no schedule set."}
            </EmptyState>
          ) : (
            <DataTable
              label="upcoming tasks"
              data={tasks}
              columns={columns}
              getRowId={(t) => t.repoId + "/" + t.kind + "/" + sourceString(t.source) + "/" + t.time}
              initialSort={{ id: "time", desc: false }}
              emptyText="Nothing is scheduled."
            />
          )
        }
      </Loaded>
    </>
  );
}

function TaskHistory({ sources, repos, repoName }) {
  const [status, setStatus] = useState("All");
  const [kind, setKind] = useState("All");
  const [source, setSource] = useState("All");
  const [repoId, setRepoId] = useState("All");
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [search, setSearch] = useState("");
  const typed = useDebounced(search, 300);
  const filters = useMemo(
    () => ({ status, kind, source, repoId, search: typed, from, to }),
    [status, kind, source, repoId, typed, from, to],
  );

  const [older, setOlder] = useState({ key: "", tasks: [] });
  const [dialog, setDialog] = useState(null);
  const notice = useNotice();
  const { busy: loadingOlder, run: runOlder } = useAction(notice);

  const state = useLoad(() => loadTasksAll(filters), [filters], { refreshMs: POLL.live });
  const key = JSON.stringify(filters);

  // Verify tasks whose result found a previous failure of the same source and mode passing again
  const health = useLoad(loadHealth, [], { refreshMs: POLL.slow });
  const clearedIds = useMemo(() => new Set(health.data?.clearedTaskIds ?? []), [health.data]);

  const first = state.data?.tasks ?? [];
  const olderTasks = older.key === key ? older.tasks.filter((t) => !first.some((f) => f.id === t.id)) : [];
  // grouping needs the server's own newest-first order, before the older page (already filtered above) is
  // concatenated on, so a group never spans the boundary between the two.
  const shown = [...groupHealthCheckRuns(first), ...groupHealthCheckRuns(olderTasks)];
  const total = state.data?.total ?? shown.length;
  const history = !!state.data?.history;
  const kinds = state.data?.kinds?.length ? state.data.kinds : [...new Set(first.map((t) => t.kind))];
  const filtering = status !== "All" || kind !== "All" || source !== "All" || repoId !== "All" || typed || from || to;

  const showOlder = () =>
    runOlder(() => loadTasksAll(filters, shown[shown.length - 1].id), {
      fail: "Could not load older tasks",
      then: (r) => setOlder({ key, tasks: [...olderTasks, ...r.tasks] }),
    });

  const details = (t) => {
    if (failedWithMessage(t)) {
      setDialog({ error: { taskId: t.id, title: taskDescription(t), message: t.errorMessage } });
      return;
    }
    loadTaskErrors(t.id)
      .then((r) =>
        setDialog({
          failures: {
            numFailed: t.failedFiles,
            ignored: t.ignoredFiles || 0,
            errors: r.errors || [],
            source: r.source,
            userName: r.userName,
            host: r.host,
            taskId: t.id,
          },
        }),
      )
      .catch((e) =>
        setDialog({
          error: {
            taskId: t.id,
            title: taskDescription(t),
            message: "Unable to load the failed files: " + errorMessage(e),
          },
        }),
      );
  };

  const columns = [
    {
      id: "started",
      header: "Started",
      accessor: (t) => t.startTime,
      cell: (t) => (
        <Link
          to={(t.kind === "Snapshot" && isSuccess(t) ? "/snapshots/of-task/" : "/tasks/") + t.id}
          data-testid="task-started"
        >
          <DateTimeText value={t.startTime} />
        </Link>
      ),
    },
    {
      id: "status",
      header: "Status",
      accessor: (t) => t.status,
      cell: (t) => <StatusCell task={t} onDetails={details} onCancel={(x) => cancelTask(x.id).then(state.refresh)} />,
    },
    {
      id: "kind",
      header: "Kind",
      accessor: (t) => t.kind,
      cell: (t) => (t.healthCheckGroup ? "Health check" : t.kind),
    },
    {
      id: "target",
      header: "Target",
      accessor: (t) => repoName(t.repoId),
      cell: (t) => (t.repoId ? repoName(t.repoId) : <Muted />),
    },
    {
      id: "src",
      header: "Src",
      accessor: (t) => resolveTaskSource(t, sources)?.source?.path,
      cell: (t) => <SrcCell task={t} sources={sources} />,
    },
    {
      id: "description",
      header: "What",
      accessor: (t) => taskWhat(t),
      cell: (t) => (
        <span title={t.description}>
          {taskWhat(t) || <Muted />}
          {failedWithMessage(t) && (
            <span className="text-danger" data-testid="task-error-inline">
              {" "}
              · {shortTaskError(t.errorMessage)}
            </span>
          )}
          {isSuccess(t) && clearedIds.has(t.id) && (
            <span className="text-success" data-testid="task-cleared-inline">
              {" "}
              · cleared a previous failure
            </span>
          )}
          {t.groupCount > 1 && (
            <span className="nx-muted small" data-testid="task-group-subtext">
              {" "}
              · checked every ~10 min since <DateTimeText value={t.firstStartTime} /> · {t.groupCount} checks collapsed
              into this row
            </span>
          )}
        </span>
      ),
    },
  ];

  return (
    <>
      <NoticeBar notice={notice} />
      <WaitingVerifies repoName={repoName} notice={notice} />
      <Toolbar>
        <Toolbar.Group label="Filter" grow>
          <Select size="sm" aria-label="Status" value={status} onChange={(v) => setStatus(v)}>
            <option value="All">Any status</option>
            {TASK_STATUSES.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </Select>
          <CommonTaskFilters
            kind={kind}
            onKind={setKind}
            kinds={kinds}
            source={source}
            onSource={setSource}
            sources={sources}
            repoId={repoId}
            onRepoId={setRepoId}
            repos={repos}
          />
          <TextInput
            size="sm"
            type="date"
            aria-label="From date"
            data-testid="tasks-from"
            value={from}
            max={to || undefined}
            onChange={(v) => setFrom(v)}
          />
          <TextInput
            size="sm"
            type="date"
            aria-label="To date"
            data-testid="tasks-to"
            value={to}
            min={from || undefined}
            onChange={(v) => setTo(v)}
          />
          <SearchBox value={search} onChange={setSearch} placeholder="Search descriptions and errors" label="Search" />
        </Toolbar.Group>
      </Toolbar>

      <Loaded state={state}>
        {() =>
          shown.length === 0 && !filtering ? (
            <EmptyState>
              A list of tasks will appear here when you create snapshots, restore, run maintenance and so on.
            </EmptyState>
          ) : (
            <>
              <div className="nx-meta" data-testid="tasks-summary">
                <span>
                  {history
                    ? `Showing ${formatCount(Math.min(shown.length, total))} of ${formatCount(total)} tasks`
                    : "Recent tasks only"}
                </span>
                {history && shown.length < total && (
                  <Button
                    size="sm"
                    variant="secondary"
                    data-testid="load-older-tasks"
                    disabled={loadingOlder}
                    onClick={showOlder}
                  >
                    {loadingOlder ? "Loading" : "Show older tasks"}
                  </Button>
                )}
              </div>
              <DataTable
                label="tasks"
                data={shown}
                columns={columns}
                getRowId={(t) => t.id}
                initialSort={{ id: "started", desc: true }}
                emptyText="No task matches the filters."
              />
            </>
          )
        }
      </Loaded>

      {dialog?.error && <TaskErrorDialog info={dialog.error} onClose={() => setDialog(null)} />}
      {dialog?.failures && <FailedFilesDialog summ={dialog.failures} onClose={() => setDialog(null)} />}
    </>
  );
}

const TASK_TABS = [
  { id: "history", label: "History" },
  { id: "future", label: "Future" },
];

export function Tasks() {
  const [tab, setTab] = useState("history");

  // Shared by both tabs' Source/Target filters (and History's Src/Repo columns), loaded once here instead
  // of once per tab -- see CommonTaskFilters above.
  const sourcesState = useLoad(loadAllSources, [], { refreshMs: POLL.lazy });
  const sources = sourcesState.data?.sources ?? [];
  const { repos, repoName } = useRepoNames();

  return (
    <Page title="Tasks">
      <TabNav tabs={TASK_TABS} active={tab} onChange={setTab} />
      {tab === "history" ? (
        <TaskHistory sources={sources} repos={repos} repoName={repoName} />
      ) : (
        <FutureTasks sources={sources} repos={repos} repoName={repoName} />
      )}
    </Page>
  );
}
