import React from "react";
import Button from "react-bootstrap/Button";
import { Link } from "react-router";
import { browseUrl, snapshotBrowse } from "../browse";
import { formatCount } from "../format";
import { DataTable, DateTimeText, Loaded, Muted, SizeText } from "../ui";
import { resolveChoice, SnapshotPicker, useSnapshotList } from "./SnapshotPicker";

/** The snapshots of one source on one target, each opening its folders (and, from there, restore). */
export function BrowseTab({ scopes, choice, onChoice }) {
  const { source, target } = resolveChoice(scopes, choice);
  const list = useSnapshotList(source, target?.repoId);

  if (!source) {
    return <Muted>There are no snapshots to browse yet.</Muted>;
  }

  const repoId = target.repoId;
  const columnsFor = (snapshots) => [
    {
      id: "start",
      header: "Snapshot",
      accessor: (s) => s.startTime,
      cell: (s) => <DateTimeText value={s.startTime} />,
    },
    {
      id: "size",
      header: () => <span title="Before dedup and compression">Logical size</span>,
      align: "end",
      accessor: (s) => s.summary?.size ?? 0,
      cell: (s) => <SizeText bytes={s.summary?.size} />,
    },
    {
      id: "files",
      header: "Files",
      align: "end",
      accessor: (s) => s.summary?.files ?? 0,
      cell: (s) => (s.summary?.files == null ? <Muted /> : formatCount(s.summary.files)),
    },
    {
      id: "actions",
      header: "",
      align: "end",
      interactive: true,
      cell: (s) => {
        const link = snapshotBrowse(source, s, snapshots[snapshots.indexOf(s) + 1]?.id, repoId);
        return (
          <span className="nx-inline">
            <Button as={Link} size="sm" variant="secondary" {...link}>
              Browse
            </Button>
            <Button
              as={Link}
              size="sm"
              variant="secondary"
              to={browseUrl(s.rootID, repoId, "/restore")}
              state={link.state}
            >
              Restore
            </Button>
          </span>
        );
      },
    },
  ];

  return (
    <div className="nx-stack">
      <SnapshotPicker scopes={scopes} choice={choice} onChange={onChoice} />
      <Loaded state={list}>
        {(snapshots) => (
          <DataTable
            label="snapshots"
            data={snapshots}
            columns={columnsFor(snapshots)}
            getRowId={(s) => s.id}
            initialSort={{ id: "start", desc: true }}
            emptyText="No snapshots of this source on this target."
          />
        )}
      </Loaded>
    </div>
  );
}
