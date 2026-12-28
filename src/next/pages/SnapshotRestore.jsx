import React from "react";
import { useLocation, useParams } from "react-router";
import { plural } from "../format";
import { browseTrail, currentFolderPath, joinPath, repoOf } from "../browse";
import { formatDateTime } from "../format";
import { RestoreForm } from "../finder/RestoreForm";
import { Page } from "../ui";

/** Restores a folder of a snapshot, or the entries ticked in it, from the folder page. */
export function SnapshotRestore() {
  const { oid } = useParams();
  const location = useLocation();
  const items = location.state?.items ?? []; // the ticked entries; none means the whole folder
  const repoID = repoOf(location.search);
  const snapshot = location.state?.snapshot;
  // this folder's place in the source, when the snapshot is known
  const originalPath = snapshot?.source?.path
    ? joinPath(snapshot.source.path, currentFolderPath(location.state))
    : undefined;

  return (
    <Page
      title="Restore"
      trail={browseTrail(location.state, oid, { repoID })}
      subtitle={items.length ? plural(items.length, "item") + " selected" : undefined}
    >
      <RestoreForm
        oid={oid}
        repoID={repoID}
        items={items}
        originalPath={originalPath}
        what={snapshot ? "the snapshot of " + formatDateTime(snapshot.startTime) : undefined}
      />
    </Page>
  );
}
