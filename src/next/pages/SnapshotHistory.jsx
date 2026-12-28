import React, { use, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import { Link, useLocation, useNavigate } from "react-router";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { reposOf, snapshotBrowse } from "../browse";
import { formatDate, formatDateTime, formatSizeChange } from "../format";
import { POLL, useAction, useLoad, useNotice } from "../hooks";
import { loadRepos, repoNameIn } from "../repos";
import {
  deleteSnapshots,
  editSnapshots,
  loadHistory,
  loadStorageStats,
  newestFirst,
  sizeJump,
  sourceFromSearch,
  withChecks,
} from "../snapshots";
import { taskDuration } from "../tasks";
import {
  Check,
  ConfirmDialog,
  CountText,
  DataTable,
  DateTimeText,
  Field,
  Loaded,
  Muted,
  NoTarget,
  NoticeBar,
  Page,
  Panel,
  SizeText,
  Stat,
  Stats,
  StatusBadge,
  TextInput,
  Toolbar,
} from "../ui";
import { FailedBadge, FailedFilesDialog, VerifiedCell, VerifyDialog, VerifyFailuresDialog } from "../ui";
import { groupVerifications, loadVerifications, verifySnapshots } from "../verification";

function Retention({ snap, onPin }) {
  return (
    <span className="nx-inline">
      {(snap.retention || []).map((l) => (
        <StatusBadge key={l} kind="neutral">
          {l}
        </StatusBadge>
      ))}
      {(snap.pins || []).map((p) => (
        <button
          key={p}
          type="button"
          className="btn btn-sm nx-icon-btn"
          title="Edit pin"
          onClick={() => onPin(snap, p)}
        >
          <StatusBadge kind="info">pin: {p}</StatusBadge>
        </button>
      ))}
    </span>
  );
}

function CheckedCell({ row }) {
  const first = formatDateTime(row.firstChecked);
  const same = formatDateTime(row.of.startTime);
  return (
    <span
      className="nx-inline"
      title={`Nothing had changed since the snapshot of ${same} (first found ${first}), so nothing new was saved.`}
    >
      <DateTimeText value={row.startTime} />
      <StatusBadge kind="info">checked, unchanged{row.checks > 1 ? ` ×${row.checks}` : ""}</StatusBadge>
    </span>
  );
}

/** The history of one source on the Target(s) the address names (?repo=a&repo=b), each in a section of its own:
 * every Target has its own, independent snapshot store. */
export function SnapshotHistory() {
  const location = useLocation();
  const source = useMemo(() => sourceFromSearch(location.search), [location.search]);
  const repoIDs = useMemo(() => reposOf(location.search), [location.search]);
  if (!repoIDs.length) {
    return <NoTarget />;
  }
  return (
    <Page trail={[{ label: "Sources", to: "/sources" }, { label: source.path }]}>
      {repoIDs.map((repoID) => (
        <TargetHistory key={repoID} source={source} repoID={repoID} labelled={repoIDs.length > 1} />
      ))}
    </Page>
  );
}

function TargetHistory({ source, repoID, labelled }) {
  const navigate = useNavigate();
  const prefs = use(UIPreferencesContext);
  const repos = useLoad(loadRepos, []);
  const targetName = repoNameIn(repos.data, repoID);
  const [showAll, setShowAll] = useState(false);
  const [selected, setSelected] = useState({});
  const notice = useNotice();
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [alsoSource, setAlsoSource] = useState(false);
  const [edit, setEdit] = useState(null); // {type: "note" | "pin", snap, pin?}
  const [text, setText] = useState("");
  const { busy, run } = useAction(notice);
  const [failures, setFailures] = useState(null);
  const [verifying, setVerifying] = useState(false);
  const [verifyFailed, setVerifyFailed] = useState(null);

  const state = useLoad(() => loadHistory(source, showAll, repoID), [source, showAll, repoID]);
  const stats = useLoad(() => loadStorageStats(source, repoID), [source, repoID, state.data]);

  const snapshots = useMemo(() => newestFirst(state.data?.snapshots), [state.data]);
  const rows = useMemo(() => withChecks(snapshots, state.data?.checks), [snapshots, state.data]);
  const ids = useMemo(() => snapshots.map((s) => s.id), [snapshots]);
  // checked every two seconds so a verification that is running shows its progress and its result
  const verif = useLoad(() => loadVerifications(ids, repoID), [ids.join(","), repoID], {
    enabled: ids.length > 0,
    refreshMs: POLL.live,
  });
  const verified = useMemo(() => groupVerifications(verif.data), [verif.data]);
  const statById = useMemo(() => Object.fromEntries((stats.data?.snapshots ?? []).map((s) => [s.id, s])), [stats.data]);
  const stored = (stats.data?.snapshots ?? []).reduce((n, s) => n + s.newBytes, 0);
  const chosen = snapshots.filter((s) => selected[s.id]);

  const afterChange = () => {
    setSelected({});
    state.reload();
  };

  const remove = () =>
    run(
      () =>
        deleteSnapshots(
          source,
          chosen.map((s) => s.id),
          alsoSource,
          repoID,
        ),
      {
        ok: () =>
          !alsoSource &&
          `Deleted ${chosen.length} ${chosen.length === 1 ? "snapshot" : "snapshots"}. The space is freed when maintenance next runs.`,
        fail: "Not deleted",
        then: () => (alsoSource ? navigate("/sources") : afterChange()),
      },
    ).then(() => setConfirmDelete(false));

  const saveEdit = (req) =>
    run(() => editSnapshots(req, repoID), {
      fail: "Not saved",
      then: () => {
        setEdit(null);
        state.reload();
      },
    });

  const startVerify = (mode, percent) =>
    run(
      () =>
        verifySnapshots(
          chosen.map((s) => s.id),
          mode,
          percent,
          repoID,
        ),
      {
        ok: (r) => {
          const n = r.started.length;
          return n
            ? `Verifying ${n} ${n === 1 ? "snapshot" : "snapshots"}, one at a time. Progress shows in the Verified column and on the Tasks page.`
            : "Those verifications are already queued or running.";
        },
        fail: "Not started",
        then: () => {
          setVerifying(false);
          verif.reload();
        },
      },
    );

  const compare = () => {
    const [a, b] = [...chosen].sort((x, y) => new Date(x.startTime) - new Date(y.startTime));
    navigate("/snapshots/diff?from=" + a.id + "&to=" + b.id + "&repo=" + encodeURIComponent(repoID));
  };

  const realColumns = [
    {
      id: "start",
      header: "Snapshot",
      accessor: (s) => s.startTime,
      cell: (s) => (
        <>
          <Link
            {...snapshotBrowse(source, s, snapshots[snapshots.indexOf(s) + 1]?.id, repoID)}
            title="Browse this snapshot"
          >
            <DateTimeText value={s.startTime} />
          </Link>
        </>
      ),
    },
    {
      id: "duration",
      header: "Duration",
      align: "end",
      accessor: (s) => new Date(s.endTime) - new Date(s.startTime),
      cell: (s) => taskDuration(s),
    },
    {
      id: "retention",
      header: "Kept as",
      cell: (s) => (
        <Retention
          snap={s}
          onPin={(snap, pin) => {
            setText(pin);
            setEdit({ type: "pin", snap, pin });
          }}
        />
      ),
    },
    {
      id: "size",
      header: () => <span title="Before dedup and compression">Logical size</span>,
      align: "end",
      accessor: (s) => s.summary?.size ?? 0,
      cell: (s) => {
        const i = snapshots.indexOf(s);
        const jump = sizeJump(s.summary?.size, snapshots[i + 1]?.summary?.size);
        return (
          <span className="nx-inline">
            {jump !== null && (
              <span
                className={jump > 0 ? "text-warning" : "nx-muted"}
                data-testid="size-jump"
                title={`Logical size changed by ${formatSizeChange(jump, !!prefs.bytesStringBase2)} compared with the previous snapshot.`}
              >
                {"⚠"} {formatSizeChange(jump, !!prefs.bytesStringBase2)}
              </span>
            )}
            <SizeText bytes={s.summary?.size} />
          </span>
        );
      },
    },
    {
      id: "new",
      header: () => <span title="Compressed data this snapshot added">New data</span>,
      align: "end",
      accessor: (s) => statById[s.id]?.newBytes ?? -1,
      cell: (s) => {
        if (stats.loading && !stats.data) {
          return <Muted>{"…"}</Muted>;
        }
        const st = statById[s.id];
        return st ? (
          <span title={`${st.newFiles} new files, ${st.newDirs} new folders`}>
            <SizeText bytes={st.newBytes} />
          </span>
        ) : (
          <Muted />
        );
      },
    },
    {
      id: "result",
      header: () => <span title="Click a failure for the files">Result</span>,
      cell: (s) => (
        <span className="nx-inline">
          {s.summary?.numFailed || s.summary?.ignored ? null : <StatusBadge kind="ok">OK</StatusBadge>}
          <FailedBadge
            summ={{ ...s.summary, source: source.path, userName: source.userName, host: source.host }}
            onOpen={setFailures}
          />
        </span>
      ),
    },
    {
      id: "verified",
      header: () => <span title="Last read-back from the NAS">Verified</span>,
      cell: (s) => <VerifiedCell info={verified[s.id]} onShowFailures={setVerifyFailed} />,
    },
    {
      id: "files",
      header: "Files",
      align: "end",
      accessor: (s) => s.summary?.files ?? 0,
      cell: (s) => <CountText n={s.summary?.files ?? 0} />,
    },
    {
      id: "dirs",
      header: "Folders",
      align: "end",
      accessor: (s) => s.summary?.dirs ?? 0,
      cell: (s) => <CountText n={s.summary?.dirs ?? 0} />,
    },
    {
      id: "actions",
      header: "",
      align: "end",
      cell: (s) =>
        s.check ? null : (
          <Button
            size="sm"
            variant={s.description ? "primary" : "secondary"}
            aria-label={"Note for " + s.id}
            title={s.description || "Add a note"}
            onClick={() => {
              setText(s.description || "");
              setEdit({ type: "note", snap: s });
            }}
          >
            {"✎"}
          </Button>
        ),
    },
  ];

  // a "checked, unchanged" row stands for runs that saved nothing: it says so in the first column and leaves
  // the rest blank, since its data is the snapshot it points at
  const columns = realColumns.map((c) =>
    c.id === "start"
      ? { ...c, cell: (s) => (s.check ? <CheckedCell row={s} /> : c.cell(s)) }
      : c.id === "actions"
        ? c
        : { ...c, cell: (s) => (s.check ? <Muted /> : c.cell(s)) },
  );

  return (
    <section data-testid="target-history-section">
      <NoticeBar notice={notice} />
      <Loaded state={state}>
        {(d) => (
          <>
            {targetName && (
              <div className={labelled ? "nx-panel-title" : "nx-muted"} data-testid="history-target">
                Target: {targetName}
              </div>
            )}
            <Panel>
              <Stats data-testid="history-summary">
                <Stat
                  label="Snapshots"
                  value={snapshots.length}
                  note={d.unfilteredCount !== d.uniqueCount ? `${d.unfilteredCount} with duplicates` : undefined}
                />
                <Stat label="Latest" value={<SizeText bytes={snapshots[0]?.summary?.size} />} note="logical size" />
                <Stat
                  label="Size on Disk"
                  value={stats.data ? <SizeText bytes={stored} /> : "…"}
                  note="after deduplication and compression"
                />
                <Stat
                  label="Oldest"
                  value={snapshots.length ? formatDate(snapshots[snapshots.length - 1].startTime) : "—"}
                />
              </Stats>
            </Panel>

            <Toolbar>
              <Toolbar.Group>
                <span className={chosen.length ? "" : "nx-muted"}>{chosen.length} Selected</span>
                <Button
                  size="sm"
                  variant="primary"
                  disabled={chosen.length !== 2}
                  onClick={compare}
                  title="Select two snapshots"
                >
                  Compare
                </Button>
                <Button
                  size="sm"
                  variant="primary"
                  disabled={chosen.length === 0}
                  onClick={() => setVerifying(true)}
                  title="Read the selected snapshots back"
                >
                  Verify
                </Button>
                <Button
                  size="sm"
                  variant="danger"
                  disabled={chosen.length === 0}
                  onClick={() => {
                    setAlsoSource(false);
                    setConfirmDelete(true);
                  }}
                >
                  Delete
                </Button>
              </Toolbar.Group>
              {(d.unfilteredCount !== d.uniqueCount || showAll) && (
                <Toolbar.Group center>
                  <Check
                    type="checkbox"
                    id="show-identical"
                    label={`Show duplicate snapshots (${d.unfilteredCount - d.uniqueCount})`}
                    checked={showAll}
                    disabled={d.unfilteredCount === d.uniqueCount && !showAll}
                    onChange={(v) => setShowAll(v)}
                  />
                </Toolbar.Group>
              )}
            </Toolbar>

            <DataTable
              label="snapshots"
              oneLine
              data={rows}
              columns={columns}
              getRowId={(s) => s.id}
              selection={{ selected, onChange: setSelected, isSelectable: (s) => !s.check }}
              rowProps={(s) => (s.check ? { className: "nx-muted", "data-testid": "check-row" } : {})}
              initialSort={{ id: "start", desc: true }}
              emptyText="This folder has no snapshots."
            />
            {snapshots.length === 0 && (
              <Button
                variant="danger"
                onClick={() => {
                  setAlsoSource(true);
                  setConfirmDelete(true);
                }}
                data-testid="delete-source"
              >
                Remove this folder and its policy
              </Button>
            )}
          </>
        )}
      </Loaded>

      {verifying && (
        <VerifyDialog count={chosen.length} busy={busy} onStart={startVerify} onCancel={() => setVerifying(false)} />
      )}
      {verifyFailed && (
        <VerifyFailuresDialog verification={verifyFailed} repoID={repoID} onClose={() => setVerifyFailed(null)} />
      )}

      <ConfirmDialog
        show={confirmDelete}
        title={alsoSource && chosen.length === 0 ? "Remove this folder?" : "Delete snapshots?"}
        confirmLabel="Delete"
        danger
        busy={busy}
        onCancel={() => setConfirmDelete(false)}
        onConfirm={remove}
      >
        {chosen.length > 0 ? (
          <p>
            Delete <b>{chosen.length}</b> selected {chosen.length === 1 ? "snapshot" : "snapshots"} of{" "}
            <span className="nx-path">{source.path}</span>? This cannot be undone.
          </p>
        ) : (
          <p>
            Remove <span className="nx-path">{source.path}</span> from the list, with its policy?
          </p>
        )}
        {chosen.length > 0 && chosen.length === snapshots.length && (
          <Check
            type="checkbox"
            id="also-source"
            label="Also remove this folder and its policy."
            checked={alsoSource}
            onChange={(v) => setAlsoSource(v)}
          />
        )}
      </ConfirmDialog>

      <ConfirmDialog
        show={edit?.type === "note"}
        title="Note on this snapshot"
        confirmLabel="Save"
        busy={busy}
        disabled={edit && text === (edit.snap.description || "")}
        onCancel={() => setEdit(null)}
        onConfirm={() => saveEdit({ snapshots: [edit.snap.id], description: text })}
      >
        <Field label="Note">
          {(id) => <TextInput id={id} as="textarea" rows={3} value={text} onChange={(v) => setText(v)} />}
        </Field>
      </ConfirmDialog>

      <ConfirmDialog
        show={edit?.type === "pin"}
        title={edit?.pin ? "Pin" : "Pin this snapshot"}
        confirmLabel={edit?.pin ? "Update" : "Pin"}
        busy={busy}
        disabled={!text || (edit && text === edit.pin)}
        onCancel={() => setEdit(null)}
        onConfirm={() =>
          saveEdit({ snapshots: [edit.snap.id], addPins: [text], removePins: edit.pin ? [edit.pin] : [] })
        }
      >
        <Field label="Name of the pin" help="Never expires.">
          {(id) => <TextInput id={id} value={text} onChange={(v) => setText(v)} />}
        </Field>
        {edit?.pin && (
          <Button
            size="sm"
            variant="secondary"
            disabled={busy}
            onClick={() => saveEdit({ snapshots: [edit.snap.id], removePins: [edit.pin] })}
          >
            Remove this pin
          </Button>
        )}
      </ConfirmDialog>

      {failures && <FailedFilesDialog summ={failures} onClose={() => setFailures(null)} />}
    </section>
  );
}
