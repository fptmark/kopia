import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { loadMountedSnapshots, mountDirectory, openMount, unmountDirectory } from "../browse";
import { formatDateTime } from "../format";
import { useAction, useLoad, useNotice } from "../hooks";
import { Chip, DataTable, DateTimeText, Field, Loaded, Muted, NoticeBar, Select, SourceChip } from "../ui";
import { MountButtons } from "./MountButtons";
import { resolveChoice, SnapshotPicker, useSnapshotList } from "./SnapshotPicker";

/** Mounts one snapshot as a folder you can open in the file manager, and lists everything mounted now. */
export function MountTab({ scopes, choice, onChoice }) {
  const { source, target } = resolveChoice(scopes, choice);
  const list = useSnapshotList(source, target?.repoId);
  const mounted = useLoad(() => loadMountedSnapshots(scopes), [scopes]);
  const [picked, setPicked] = useState("");
  const notice = useNotice();
  const { busy, run } = useAction(notice);

  if (!source) {
    return <Muted>There are no snapshots to mount yet.</Muted>;
  }

  const snapshots = list.data ?? [];
  // the newest snapshot unless another of this list was picked
  const snapshot = snapshots.find((s) => s.id === picked) ?? snapshots[0];

  const columns = [
    {
      id: "source",
      header: "Source",
      accessor: (m) => m.source?.path ?? "",
      cell: (m) => (m.source ? <SourceChip source={m.source} /> : <Muted>unknown</Muted>),
    },
    { id: "target", header: "Target", accessor: (m) => m.target, cell: (m) => <Chip>{m.target}</Chip> },
    {
      id: "snapshot",
      header: "Snapshot",
      accessor: (m) => m.snapshot?.startTime ?? "",
      cell: (m) => (m.snapshot ? <DateTimeText value={m.snapshot.startTime} /> : <Muted />),
    },
    {
      id: "actions",
      header: "",
      align: "end",
      interactive: true,
      cell: (m) => (
        <span className="nx-inline">
          <MountButtons
            path={m.path}
            busy={busy}
            onView={() => run(() => openMount(m.root, m.repoId), { fail: "Not opened" })}
            onUnmount={() =>
              run(() => unmountDirectory(m.root, m.repoId), {
                ok: "Unmounted.",
                fail: "Not unmounted",
                then: mounted.reload,
              })
            }
          />
        </span>
      ),
    },
  ];

  return (
    <div className="nx-stack">
      <SnapshotPicker scopes={scopes} choice={choice} onChange={(c) => (setPicked(""), onChoice(c))} />
      <div className="nx-row">
        <Field label="Snapshot">
          {(id) => (
            <Select
              id={id}
              value={snapshot?.id ?? ""}
              onChange={setPicked}
              options={snapshots.map((s, i) => [s.id, formatDateTime(s.startTime) + (i === 0 ? " (newest)" : "")])}
            />
          )}
        </Field>
        <Button
          variant="primary"
          className="nx-end"
          disabled={busy || !snapshot}
          data-testid="mount-snapshot"
          onClick={() =>
            run(() => mountDirectory(snapshot.rootID, target.repoId), {
              ok: "Mounted.",
              fail: "Not mounted",
              then: mounted.reload,
            })
          }
        >
          Mount
        </Button>
      </div>
      <NoticeBar notice={notice} />
      <h2 className="fs-6">Mounted now</h2>
      <Loaded state={mounted}>
        {(items) => (
          <DataTable
            label="mounted snapshots"
            data={items}
            columns={columns}
            getRowId={(m) => m.repoId + m.root}
            paged={false}
            emptyText="Nothing is mounted."
          />
        )}
      </Loaded>
    </div>
  );
}
