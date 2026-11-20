import { api } from "./api";
import { formatDateTime } from "./format";
import { useLoad } from "./hooks";
import { historyUrl, loadDiff, loadHistory, newestFirst } from "./snapshots";
import { objectLink } from "../utils/formatutils";

/** A folder of a snapshot; with the path of its source the failures that ignore rules cover are left out of its counts. */
export const loadDirectory = (oid, source) =>
  api.get("/api/v1/objects/" + oid, source ? { params: { source } } : undefined).then((r) => r.data);
export const loadMount = (oid) =>
  api.get("/api/v1/mounts/" + oid).then(
    (r) => r.data,
    () => ({}),
  );
export const mountDirectory = (oid) => api.post("/api/v1/mounts", { root: oid }).then((r) => r.data);
export const unmountDirectory = (oid) => api.delete("/api/v1/mounts/" + oid);
export const loadSnapshotTask = (snapshotId) =>
  api.get("/api/v1/snapshots/task", { params: { snapshotId } }).then((r) => r.data.taskId);

/** The link that opens a snapshot in the browser, with the state its breadcrumbs and facts are drawn from. */
export const snapshotBrowse = (source, snapshot, previousId) => ({
  to: objectLink(snapshot.rootID),
  state: { label: formatDateTime(snapshot.startTime), snapshot: { ...snapshot, source, previousId } },
});

/**
 * The link that opens one snapshot of a source in the browser, found by its ID, or null when it is no longer
 * there. Used wherever only the ID is known (a task, a notification).
 */
export async function loadSnapshotBrowse(source, snapshotId) {
  const list = newestFirst((await loadHistory(source, true)).snapshots);
  const i = list.findIndex((s) => s.id === snapshotId);
  return i < 0 ? null : snapshotBrowse(source, list[i], list[i + 1]?.id);
}

/** Files added/modified/removed since a snapshot's predecessor, or not-loading state when it has none. */
export function useSnapshotDiff(snapshot) {
  return useLoad(() => loadDiff(snapshot.previousId, snapshot.id), [snapshot?.id, snapshot?.previousId], {
    enabled: !!snapshot?.previousId,
  });
}

export const startRestore = (req) => api.post("/api/v1/restore", req).then((r) => r.data);

const SNAPSHOTS = { label: "Sources", to: "/snapshots" };

/**
 * The breadcrumbs for a page inside a snapshot: Sources, the source (its history), then each folder opened on the
 * way (the router state of each page carries {label, oid, prevState, snapshot}). The folder being shown is the
 * last one; it is a link too unless current is set.
 */
export function browseTrail(state, oid, { current = false } = {}) {
  const chain = [];
  for (let s = state; s; s = s.prevState) {
    chain.unshift(s);
  }

  // opened from another page (a FromLink): that page's trail is where this one starts
  const root = chain[0]?.from;
  const trail = root ? [...root] : [SNAPSHOTS];
  if (!root && state?.snapshot?.source) {
    trail.push({ label: state.snapshot.source.path, to: historyUrl(state.snapshot.source) });
  }

  chain.forEach((s, i) => {
    const last = i === chain.length - 1;
    const at = last ? oid : (s.oid ?? s.snapshot?.rootID);
    const crumb = { label: s.label };
    if (at && !(last && current)) {
      crumb.to = "/snapshots/dir/" + at;
      crumb.state = { ...s, items: undefined };
    }
    trail.push(crumb);
  });

  return trail;
}

/**
 * The relative path (no leading slash) of the folder currently open, from the same breadcrumb chain
 * browseTrail reads: state.prevState walked back to its root. The chain's first entry is the snapshot's own
 * date label (set by snapshotBrowse), not a path segment, so it's skipped; every entry after it is a
 * folder's own name, from when its link was clicked (see the "name" column's cell in SnapshotDirectory).
 */
export function currentFolderPath(state) {
  const chain = [];
  for (let s = state; s; s = s.prevState) {
    chain.unshift(s);
  }
  return chain
    .slice(1)
    .map((s) => s.label)
    .join("/");
}

/** The relative path of an entry inside the folder currently open -- what the handling control and the
 * rules-status lookup need, since neither knows about Kopia's own object ids. */
export function entryPath(state, name) {
  const dir = currentFolderPath(state);
  return dir ? dir + "/" + name : name;
}

/** The size shown for a directory entry: a file's own, or a folder's total. */
export function entrySize(item) {
  return item.size || item.summ?.size || 0;
}

/** Link target of an entry: a folder opens in the browser, a file downloads. */
export function entryLink(item) {
  return item.obj.startsWith("k")
    ? { page: true, to: "/snapshots/dir/" + item.obj }
    : { page: false, href: "/api/v1/objects/" + item.obj + "?fname=" + encodeURIComponent(item.name) };
}

/** The request that restores a snapshot folder; the destination's ending decides between files, zip and tar. */
export function restoreRequest(oid, form) {
  const dst = form.destination.trim();
  const req = {
    root: oid,
    options: {
      incremental: form.incremental,
      ignoreErrors: form.continueOnErrors,
      restoreDirEntryAtDepth: Number(form.restoreDirEntryAtDepth),
      minSizeForPlaceholder: Number(form.minSizeForPlaceholder),
    },
  };

  if (dst.endsWith(".zip")) {
    req.zipFile = dst;
    req.uncompressedZip = form.uncompressedZip;
  } else if (dst.endsWith(".tar")) {
    req.tarFile = dst;
  } else {
    req.fsOutput = {
      targetPath: dst,
      skipOwners: !form.restoreOwnership,
      skipPermissions: !form.restorePermissions,
      skipTimes: !form.restoreModTimes,
      ignorePermissionErrors: form.ignorePermissionErrors,
      overwriteFiles: form.overwriteFiles,
      overwriteDirectories: form.overwriteDirectories,
      overwriteSymlinks: form.overwriteSymlinks,
      writeFilesAtomically: form.writeFilesAtomically,
      writeSparseFiles: form.writeSparseFiles,
    };
  }

  return req;
}

export const RESTORE_DEFAULTS = {
  destination: "",
  incremental: true,
  continueOnErrors: false,
  restoreOwnership: true,
  restorePermissions: true,
  restoreModTimes: true,
  uncompressedZip: true,
  overwriteFiles: false,
  overwriteDirectories: false,
  overwriteSymlinks: false,
  ignorePermissionErrors: true,
  writeFilesAtomically: false,
  writeSparseFiles: false,
  restoreDirEntryAtDepth: 1000,
  minSizeForPlaceholder: 0,
};
