import React, { useEffect, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import { Link } from "react-router";
import {
  browseUrl,
  entryLink,
  entryPath,
  entrySize,
  joinPath,
  loadDirectory,
  loadSnapshotTask,
  useSnapshotDiff,
} from "../browse";
import { useLoad } from "../hooks";
import { FileActions } from "./FileActions";
import { loadRulesStatus } from "../rules";
import {
  CountText,
  DataTable,
  DateTimeText,
  FailedBadge,
  FailedFilesDialog,
  FromLink,
  HandlingBadge,
  Loaded,
  Muted,
  SizeText,
  Toolbar,
} from "../ui";

/** status for every entry of the open folder, keyed by its path; reloaded once the folder's entries change. */
function useDirRulesStatus(sourcePath, state, entries) {
  const [status, setStatus] = useState({});
  const [reloadAt, setReloadAt] = useState(0);

  useEffect(() => {
    if (!sourcePath || !entries.length) {
      setStatus({});
      return undefined;
    }

    let canceled = false;
    const items = entries.map((x) => ({ path: entryPath(state, x.name), isDir: x.type === "d" }));
    loadRulesStatus(sourcePath, items).then((byPath) => {
      if (!canceled) {
        setStatus(byPath);
      }
    });

    return () => {
      canceled = true;
    };
  }, [sourcePath, state, entries, reloadAt]);

  return { status, reload: () => setReloadAt((n) => n + 1) };
}

/** What snapshot is being browsed: when, how big, and what changed since the one before it. */
function SnapshotFacts({ snapshot, taskId, repoID }) {
  const diff = useSnapshotDiff(snapshot, repoID);
  const n = (v) => (diff.data ? <CountText n={v} /> : diff.loading ? "…" : "—");
  return (
    <div className="nx-facts" data-testid="snapshot-facts">
      <span>
        <Muted>Date:</Muted> <DateTimeText long value={snapshot.startTime} />
      </span>
      <span>
        <Muted>Size:</Muted> <SizeText bytes={snapshot.summary?.size} />
      </span>
      {snapshot.previousId && (
        <>
          <span>
            <Muted>Files Added:</Muted> {n(diff.data?.added)}
          </span>
          <span>
            <Muted>Modified:</Muted> {n(diff.data?.modified)}
          </span>
          <span>
            <Muted>Deleted:</Muted> {n(diff.data?.removed)}
          </span>
        </>
      )}
      {taskId && (
        <FromLink to={"/tasks/" + taskId} data-testid="snapshot-details">
          Details
        </FromLink>
      )}
    </div>
  );
}

/**
 * The contents of one folder of a snapshot: facts about the snapshot, Restore, and the entries (a folder opens
 * the page for it, a file can be opened or shown). state is what the breadcrumbs and links are drawn from -- the
 * router state of the page that opened this folder ({label, oid, prevState, snapshot}). root marks the top of the
 * snapshot, where Restore means the whole snapshot.
 */
export function FolderView({ oid, repoID, state, root = false }) {
  const source = state?.snapshot?.source;
  const dir = useLoad(() => loadDirectory(oid, source?.path, repoID), [oid, source?.path, repoID]);
  const snapshotId = state?.snapshot?.id;
  const task = useLoad(() => loadSnapshotTask(snapshotId, repoID).catch(() => ""), [snapshotId, repoID], {
    enabled: !!snapshotId,
  });
  const [failures, setFailures] = useState(null);
  const [selected, setSelected] = useState({});
  // a stable [] (not a fresh literal every render) while loading, so the status effect below doesn't fire
  // on every render
  const entries = useMemo(() => dir.data?.entries ?? [], [dir.data]);
  const rulesStatus = useDirRulesStatus(source?.path, state, entries);

  const columns = [
    {
      id: "name",
      header: "Name",
      accessor: (x) => (x.type === "d" ? "0" : "1") + x.name.toLowerCase(),
      cell: (x) => {
        const l = entryLink(x, repoID);
        const label = x.type === "d" ? x.name + "/" : x.name;
        return l.page ? (
          <Link to={l.to} state={{ label: x.name, oid: x.obj, prevState: state, snapshot: state?.snapshot }}>
            {label}
          </Link>
        ) : (
          label
        );
      },
    },
    {
      id: "actions",
      header: "",
      interactive: true,
      cell: (x) =>
        x.type === "d" ? null : (
          <FileActions
            entry={x}
            repoID={repoID}
            path={source?.path ? joinPath(source.path, entryPath(state, x.name)) : entryPath(state, x.name)}
          />
        ),
    },
    { id: "mtime", header: "Modified", accessor: (x) => x.mtime, cell: (x) => <DateTimeText value={x.mtime} /> },
    {
      id: "size",
      header: "Size",
      align: "end",
      accessor: (x) => entrySize(x),
      cell: (x) => (
        <>
          <SizeText bytes={entrySize(x)} />
          <FailedBadge
            summ={
              x.summ?.numFailed
                ? { ...x.summ, source: source?.path, userName: source?.userName, host: source?.host }
                : null
            }
            onOpen={setFailures}
          />
        </>
      ),
    },
    {
      id: "files",
      header: "Files",
      align: "end",
      accessor: (x) => x.summ?.files ?? -1,
      cell: (x) => (x.summ ? <CountText n={x.summ.files} /> : ""),
    },
    {
      id: "dirs",
      header: "Folders",
      align: "end",
      accessor: (x) => x.summ?.dirs ?? -1,
      cell: (x) => (x.summ ? <CountText n={x.summ.dirs} /> : ""),
    },
    ...(source?.path
      ? [
          {
            id: "handling",
            header: "Handling",
            cell: (x) => {
              const path = entryPath(state, x.name);
              return (
                <HandlingBadge
                  source={source.path}
                  path={path}
                  isDir={x.type === "d"}
                  status={rulesStatus.status[path]}
                  onChange={rulesStatus.reload}
                />
              );
            },
          },
        ]
      : []),
  ];

  const ticked = entries.filter((x) => selected[x.obj + x.name]);

  return (
    <>
      {state?.snapshot && <SnapshotFacts snapshot={state.snapshot} taskId={task.data} repoID={repoID} />}
      <Toolbar>
        <Toolbar.Group>
          <Button
            as={FromLink}
            variant="primary"
            to={browseUrl(oid, repoID, "/restore")}
            state={{ ...state, items: ticked.map((x) => ({ obj: x.obj, name: x.name })) }}
            data-testid="restore"
          >
            {ticked.length
              ? `Restore ${ticked.length} selected`
              : root
                ? "Restore this snapshot"
                : "Restore this folder"}
          </Button>
        </Toolbar.Group>
      </Toolbar>
      <Loaded state={dir}>
        {(d) => (
          <DataTable
            label="folder contents"
            data={d.entries || []}
            columns={columns}
            getRowId={(x) => x.obj + x.name}
            selection={{ selected, onChange: setSelected }}
            initialSort={{ id: "name", desc: false }}
            emptyText="This folder is empty."
          />
        )}
      </Loaded>
      {failures && <FailedFilesDialog summ={failures} onClose={() => setFailures(null)} />}
    </>
  );
}
