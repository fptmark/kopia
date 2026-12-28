import React from "react";
import { Navigate, useParams } from "react-router";
import { loadSnapshotBrowse } from "../browse";
import { useLoad } from "../hooks";
import { loadTask, loadTaskErrors } from "../tasks";

/**
 * Opens the snapshot a snapshot task made in the snapshot browser, the same page as from History. A task that
 * made no snapshot (failed, running, or from before snapshot IDs were recorded) shows the task instead.
 */
export function TaskSnapshot() {
  const { tid } = useParams();
  const found = useLoad(async () => {
    const [t, task] = await Promise.all([loadTaskErrors(tid), loadTask(tid)]);
    if (!t.snapshotId || !t.source || !task.repoId) {
      return null;
    }
    // the snapshot is on the target the task ran against
    return loadSnapshotBrowse({ host: t.host, userName: t.userName, path: t.source }, t.snapshotId, task.repoId);
  }, [tid]);

  if (found.loading) {
    return null;
  }

  return found.data ? <Navigate replace {...found.data} /> : <Navigate replace to={"/tasks/" + tid} />;
}
