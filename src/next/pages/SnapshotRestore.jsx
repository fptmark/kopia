import React from "react";
import { useLocation, useParams } from "react-router";
import { browseTrail, currentFolderPath, joinPath, repoOf } from "../browse";
import { RestoreForm } from "../finder/RestoreForm";
import { formatDateTime, plural } from "../format";
import { repoNameIn, useRepoNames } from "../repos";
import { NoTarget, Page } from "../ui";

/**
 * Restores a snapshot, a folder of one, or the entries ticked in it -- the page every Restore button of Browse
 * leads to. It opens with a line saying what is being restored, from when and from which target.
 */
export function SnapshotRestore() {
  const { oid } = useParams();
  const location = useLocation();
  const items = location.state?.items ?? []; // the ticked entries; none means the whole folder
  const repoID = repoOf(location.search);
  const snapshot = location.state?.snapshot;
  const { repos } = useRepoNames();
  // this folder's place in the source, when the snapshot is known
  const originalPath = snapshot?.source?.path
    ? joinPath(snapshot.source.path, currentFolderPath(location.state))
    : undefined;
  const when = snapshot ? "the snapshot of " + formatDateTime(snapshot.startTime) : undefined;
  const target = repoID && repos.length ? " on " + repoNameIn(repos, repoID) : "";
  const subject = items.length ? plural(items.length, "selected item") + " from " : "";
  const summary = originalPath
    ? `Restoring ${subject}${originalPath} from ${when}${target}.`
    : items.length
      ? `Restoring ${plural(items.length, "selected item")}.`
      : undefined;

  if (!repoID) {
    return <NoTarget />;
  }

  return (
    <Page title="Restore" trail={browseTrail(location.state, oid, { repoID })}>
      <RestoreForm oid={oid} repoID={repoID} items={items} originalPath={originalPath} what={when} summary={summary} />
    </Page>
  );
}
