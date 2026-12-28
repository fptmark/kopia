import React, { useState } from "react";
import { formatDateTime } from "../format";
import { Field, Loaded, Muted, Select } from "../ui";
import { RestoreForm } from "./RestoreForm";
import { resolveChoice, SnapshotPicker, useSnapshotList } from "./SnapshotPicker";

/** Restores a whole snapshot: pick the source, target and snapshot (the newest unless another is chosen), then where to. */
export function RestoreTab({ scopes, choice, onChoice }) {
  const { source, target } = resolveChoice(scopes, choice);
  const list = useSnapshotList(source, target?.repoId);
  const [picked, setPicked] = useState("");

  if (!source) {
    return <Muted>There are no snapshots to restore yet.</Muted>;
  }

  return (
    <div className="nx-stack">
      <SnapshotPicker scopes={scopes} choice={choice} onChange={(c) => (setPicked(""), onChoice(c))} />
      <Loaded state={list}>
        {(snapshots) => {
          // the newest snapshot unless another of this list was picked
          const snapshot = snapshots.find((s) => s.id === picked) ?? snapshots[0];
          return snapshot ? (
            <>
              <Field label="Snapshot">
                {(id) => (
                  <Select
                    id={id}
                    value={snapshot.id}
                    onChange={setPicked}
                    options={snapshots.map((s, i) => [
                      s.id,
                      formatDateTime(s.startTime) + (i === 0 ? " (newest)" : ""),
                    ])}
                  />
                )}
              </Field>
              <RestoreForm
                key={snapshot.rootID + target.repoId}
                oid={snapshot.rootID}
                repoID={target.repoId}
                originalPath={source.path}
                what={"the snapshot of " + formatDateTime(snapshot.startTime)}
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
