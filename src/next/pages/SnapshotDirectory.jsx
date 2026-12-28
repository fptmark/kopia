import React from "react";
import { useLocation, useParams } from "react-router";
import { browseTrail, repoOf } from "../browse";
import { FolderView } from "../finder/FolderView";
import { NoTarget, Page } from "../ui";

/** One folder of a snapshot, reached by clicking through from Snapshots > Browse. */
export function SnapshotDirectory() {
  const { oid } = useParams();
  const location = useLocation();
  const repoID = repoOf(location.search);
  if (!repoID) {
    return <NoTarget />;
  }

  return (
    <Page trail={browseTrail(location.state, oid, { current: true, repoID })}>
      <FolderView oid={oid} repoID={repoID} state={location.state} />
    </Page>
  );
}
