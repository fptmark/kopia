import React, { useState } from "react";
import { snapshotBrowse } from "../browse";
import { formatDateTime } from "../format";
import { Field, Loaded, Muted, Notice, Select } from "../ui";
import { FolderView } from "./FolderView";
import { resolveChoice, SnapshotPicker, useSnapshotList } from "./SnapshotPicker";

/**
 * One snapshot's top-level folders, listed under the pickers (the newest snapshot unless another is chosen).
 * A folder opens its own page, with breadcrumbs back here. Restore is the button above the list: the whole snapshot,
 * or what is ticked.
 */
export function BrowseTab({ scopes, choice, onChoice, snapshotId = "" }) {
  const { source, target } = resolveChoice(scopes, choice);
  const list = useSnapshotList(source, target?.repoId);
  const [picked, setPicked] = useState(snapshotId);

  if (!source) {
    return <Muted>There are no snapshots to browse yet.</Muted>;
  }

  return (
    <div className="nx-stack">
      <SnapshotPicker scopes={scopes} choice={choice} onChange={(c) => (setPicked(""), onChoice(c))} />
      <Loaded state={list}>
        {(snapshots) => {
          const found = snapshots.findIndex((s) => s.id === picked);
          const i = Math.max(0, found);
          const snapshot = snapshots[i];
          return snapshot ? (
            <>
              {picked && found < 0 && (
                <Notice kind="warning">That snapshot is no longer there. Showing the newest one.</Notice>
              )}
              <Field label="Snapshot">
                {(id) => (
                  <Select
                    id={id}
                    value={snapshot.id}
                    onChange={setPicked}
                    options={snapshots.map((s, n) => [
                      s.id,
                      formatDateTime(s.startTime) + (n === 0 ? " (newest)" : ""),
                    ])}
                  />
                )}
              </Field>
              <FolderView
                key={snapshot.rootID + target.repoId}
                root
                oid={snapshot.rootID}
                repoID={target.repoId}
                state={snapshotBrowse(source, snapshot, snapshots[i + 1]?.id, target.repoId).state}
              />
            </>
          ) : (
            <Muted>No snapshots of this source on this target.</Muted>
          );
        }}
      </Loaded>
    </div>
  );
}
