import { api } from "./api";
import { formatDateTime } from "./format";
import { useLoad } from "./hooks";
import { historyUrl, loadDiff, loadHistory, newestFirst, parseSourceString } from "./snapshots";
import { repoPath } from "./repository";

/**
 * Every page inside a snapshot works on one Target. Its id travels in the address as ?repo=<id> (the same way the
 * History page gets it); no id means the default target.
 */
export const repoOf = (search) => new URLSearchParams(search).get("repo") || undefined;

/** The address of a folder of a snapshot (suffix "/restore" for its restore page), on the given Target. */
export const browseUrl = (oid, repoID, suffix = "") =>
  "/snapshots/dir/" + oid + suffix + (repoID ? "?repo=" + encodeURIComponent(repoID) : "");

/** Where a file of a snapshot is read from, on the given Target. */
export const objectUrl = (oid, name, repoID) =>
  repoPath(repoID, "/api/v1/objects/" + oid) + (name ? "?fname=" + encodeURIComponent(name) : "");

/** A folder of a snapshot; with the path of its source the failures that ignore rules cover are left out of its counts. */
export const loadDirectory = (oid, source, repoID) =>
  api.get(repoPath(repoID, "/api/v1/objects/" + oid), source ? { params: { source } } : undefined).then((r) => r.data);
export const loadMount = (oid, repoID) =>
  api.get(repoPath(repoID, "/api/v1/mounts/" + oid)).then(
    (r) => r.data,
    () => ({}),
  );
export const mountDirectory = (oid, repoID) =>
  api.post(repoPath(repoID, "/api/v1/mounts"), { root: oid }).then((r) => r.data);
/** Shows a mounted snapshot in the file manager (Finder, Explorer, ...) of the machine Kopia runs on. */
export const openMount = (oid, repoID) => api.post(repoPath(repoID, "/api/v1/mounts/" + oid + "/open"), {});
export const unmountDirectory = (oid, repoID) => api.delete(repoPath(repoID, "/api/v1/mounts/" + oid));
/** What one target has mounted: [{path, root}]. */
export const loadMounts = (repoID) => api.get(repoPath(repoID, "/api/v1/mounts")).then((r) => r.data.items ?? []);

/**
 * Every snapshot mounted on any target, with the source and snapshot each is of. scopes is searchScopes' list (the
 * server only knows a mount by its root folder, so the snapshot is found among the histories of what the target has).
 * Returns [{repoId, target, root, path, source, snapshot}], where source and snapshot are absent when not found.
 */
export async function loadMountedSnapshots(scopes) {
  const targets = new Map();
  for (const s of scopes) {
    for (const t of s.targets) {
      targets.set(t.repoId, t.name);
    }
  }
  const out = [];
  for (const [repoId, target] of targets) {
    const mounts = await loadMounts(repoId).catch(() => []);
    for (const m of mounts) {
      let found = null;
      for (const s of scopes.filter((x) => x.targets.some((t) => t.repoId === repoId))) {
        const source = parseSourceString(s.source);
        const { snapshots } = await loadHistory(source, true, repoId).catch(() => ({ snapshots: [] }));
        const snapshot = (snapshots ?? []).find((x) => x.rootID === m.root);
        if (snapshot) {
          found = { source, snapshot };
          break;
        }
      }
      out.push({ repoId, target, root: m.root, path: m.path, ...found });
    }
  }
  return out;
}

export const loadSnapshotTask = (snapshotId, repoID) =>
  api.get(repoPath(repoID, "/api/v1/snapshots/task"), { params: { snapshotId } }).then((r) => r.data.taskId);

/** The link that opens a snapshot in the browser, with the state its breadcrumbs and facts are drawn from. */
export const snapshotBrowse = (source, snapshot, previousId, repoID) => ({
  to: browseUrl(snapshot.rootID, repoID),
  state: { label: formatDateTime(snapshot.startTime), snapshot: { ...snapshot, source, previousId } },
});

/**
 * The link that opens one snapshot of a source in the browser, found by its ID, or null when it is no longer
 * there. Used wherever only the ID is known (a task, a notification).
 */
export async function loadSnapshotBrowse(source, snapshotId, repoID) {
  const list = newestFirst((await loadHistory(source, true, repoID)).snapshots);
  const i = list.findIndex((s) => s.id === snapshotId);
  return i < 0 ? null : snapshotBrowse(source, list[i], list[i + 1]?.id, repoID);
}

/** Files added/modified/removed since a snapshot's predecessor, or not-loading state when it has none. */
export function useSnapshotDiff(snapshot, repoID) {
  return useLoad(
    () => loadDiff(snapshot.previousId, snapshot.id, repoID),
    [snapshot?.id, snapshot?.previousId, repoID],
    {
      enabled: !!snapshot?.previousId,
    },
  );
}

export const startRestore = (req, repoID) => api.post(repoPath(repoID, "/api/v1/restore"), req).then((r) => r.data);

const SNAPSHOTS = { label: "Sources", to: "/sources" };

/**
 * The breadcrumbs for a page inside a snapshot: Sources, the source (its history), then each folder opened on the
 * way (the router state of each page carries {label, oid, prevState, snapshot}). The folder being shown is the
 * last one; it is a link too unless current is set.
 */
export function browseTrail(state, oid, { current = false, repoID } = {}) {
  const chain = [];
  for (let s = state; s; s = s.prevState) {
    chain.unshift(s);
  }

  const trail = [SNAPSHOTS];
  if (state?.snapshot?.source) {
    trail.push({ label: state.snapshot.source.path, to: historyUrl(state.snapshot.source, repoID) });
  }

  chain.forEach((s, i) => {
    const last = i === chain.length - 1;
    const at = last ? oid : (s.oid ?? s.snapshot?.rootID);
    const crumb = { label: s.label };
    if (at && !(last && current)) {
      crumb.to = browseUrl(at, repoID);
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
export function entryLink(item, repoID) {
  return item.obj.startsWith("k")
    ? { page: true, to: browseUrl(item.obj, repoID) }
    : { page: false, href: objectUrl(item.obj, item.name, repoID) };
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
