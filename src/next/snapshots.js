import { api } from "./api";
import { sizeDisplayName } from "./format";
import { repoPath } from "./repository";
import { sourceQueryStringParams } from "../utils/policyutil";

export { sourceQueryStringParams };

/** "12 GB / 40 GB 30%" for a running upload; the total is only known when Kopia could estimate it. */
export function uploadProgress(u, base2) {
  if (!u) {
    return "";
  }
  const done = u.hashedBytes + u.cachedBytes;
  let text = sizeDisplayName(done, base2);
  if (u.estimatedBytes) {
    text += " / " + sizeDisplayName(u.estimatedBytes, base2);
    const percent = Math.round((done * 1000) / u.estimatedBytes) / 10;
    if (percent <= 100) {
      text += " " + percent + "%";
    }
  }
  return text;
}

/** Every source across every connected repo, grouped by path: {sources: [{source, repos: [...]}], ...}. */
export function loadAllSources() {
  return api.get("/api/v1/sources-all").then((r) => r.data);
}

/** Assigns a source to one repo (New Source, or adding a repo to an already-created source). */
export function createSource(repoID, req) {
  return api.post(repoPath(repoID, "/api/v1/sources"), req).then((r) => r.data);
}

/** Records a folder as a source with no target yet (resolved to its owner through the given connected repo). */
export function rememberSource(repoID, path) {
  return api.post(repoPath(repoID, "/api/v1/sources/remember"), { path }).then((r) => r.data);
}

/** Removes a source from one repo. keepSnapshots leaves its manifests/policy (and retention) in place
 * with no new snapshot ever scheduled there again; otherwise its data in that repo is deleted outright. */
export function unassignSource(repoID, source, keepSnapshots) {
  return api.post(repoPath(repoID, "/api/v1/sources/unassign"), { source, keepSnapshots });
}

/** Deletes a source entirely. Distinct from unassignSource, which only ever touches one target and never
 * removes the source's own record -- call unassignSource for each of the source's currently assigned
 * targets first, then this, once, to remove the source itself (it's fine even if it already has none). */
export function forgetSource(source) {
  return api.post("/api/v1/sources/forget", { source });
}

export function startSnapshot(source, repoID) {
  return api.post(repoPath(repoID, "/api/v1/sources/upload") + "?" + sourceQueryStringParams(source), {});
}

export function cancelSnapshot(source, repoID) {
  return api.post(repoPath(repoID, "/api/v1/sources/cancel") + "?" + sourceQueryStringParams(source), {});
}

/** Fetches the latest from each of these Targets' repositories. */
export function syncRepositories(repoIDs) {
  return Promise.all(repoIDs.map((id) => api.post(repoPath(id, "/api/v1/repo/sync"), {})));
}

/** Who a source belongs to: "user@host". */
export function ownerName(source) {
  return source.userName + "@" + source.host;
}

/** The owner this server runs as ("user@host"), from a response that carries localUsername and localHost. */
export function localOwner(d) {
  return d.localUsername + "@" + d.localHost;
}

/** A source as Kopia writes it, user@host:/path: its name on the command line and its identity in a list. */
export function sourceString(source) {
  return ownerName(source) + ":" + source.path;
}

/** A source string (user@host:/path) back into {userName, host, path}. */
export function parseSourceString(s) {
  const i = s.indexOf(":");
  const owner = i < 0 ? "" : s.slice(0, i);
  const at = owner.lastIndexOf("@");
  return {
    userName: owner.slice(0, at < 0 ? 0 : at),
    host: at < 0 ? owner : owner.slice(at + 1),
    path: i < 0 ? s : s.slice(i + 1),
  };
}

/** The path out of a source string the server already wrote as user@host:/path (the inverse of sourceString,
 * for the few places -- a failing verification -- that get the string instead of {userName, host, path}). */
export function sourcePathFromString(s) {
  const i = s.indexOf(":");
  return i < 0 ? s : s.slice(i + 1);
}

/** The failed-files summary of a source's newest snapshot, with what the dialog needs to act on it. */
export function failedSummary(row) {
  const summ = row.lastSnapshot?.rootEntry?.summ;
  if (!summ || !(summ.numFailed || summ.ignored)) {
    return null;
  }
  return { ...summ, source: row.source.path, userName: row.source.userName, host: row.source.host };
}

/** A source from the page's query string (host, userName, path). */
export function sourceFromSearch(search) {
  const q = new URLSearchParams(search);
  return { host: q.get("host") ?? "", userName: q.get("userName") ?? "", path: q.get("path") ?? "" };
}

/** Snapshots newest first: the order every list and "the one before it" is worked out in. */
export function newestFirst(snapshots) {
  return [...(snapshots ?? [])].sort((a, b) => new Date(b.startTime) - new Date(a.startTime));
}

/**
 * The history table's rows: the real snapshots, plus one row per snapshot a later run found unchanged ("checked,
 * unchanged"). Such a run saves nothing, so the server keeps it against the snapshot it proved identical; the row sits
 * at the time of the last check, and its checks count says how many runs it stands for.
 */
export function withChecks(snapshots, checks) {
  const byId = Object.fromEntries((snapshots ?? []).map((s) => [s.id, s]));
  const rows = (checks ?? [])
    .filter((c) => byId[c.snapshotId])
    .map((c) => ({
      id: "check:" + c.snapshotId,
      check: true,
      of: byId[c.snapshotId],
      startTime: c.lastChecked,
      endTime: c.lastChecked,
      firstChecked: c.firstChecked,
      checks: c.checks,
    }));
  return newestFirst([...(snapshots ?? []), ...rows]);
}

export function loadHistory(source, all, repoID) {
  return api
    .get(repoPath(repoID, "/api/v1/snapshots") + "?" + sourceQueryStringParams(source) + (all ? "&all=1" : ""))
    .then((r) => r.data);
}

/** What each snapshot added to the repository: {snapshots: [{id, newBytes, newFiles, newDirs}]}. */
export function loadStorageStats(source, repoID) {
  return api
    .get(repoPath(repoID, "/api/v1/snapshots/storage-stats") + "?" + sourceQueryStringParams(source))
    .then((r) => r.data);
}

export function deleteSnapshots(source, ids, deleteSourceAndPolicy = false, repoID) {
  return api.post(repoPath(repoID, "/api/v1/snapshots/delete"), {
    source,
    snapshotManifestIds: ids,
    deleteSourceAndPolicy,
  });
}

export function editSnapshots(req, repoID) {
  return api.post(repoPath(repoID, "/api/v1/snapshots/edit"), req);
}

/**
 * How much a snapshot's logical size differs from the previous one, when that is worth a warning: more than
 * 25% and more than 100 MB. Returns the change in bytes, or null.
 */
export function sizeJump(size, previousSize) {
  if (size === undefined || previousSize === undefined || previousSize === 0) {
    return null;
  }
  const diff = size - previousSize;
  return Math.abs(diff) < 100e6 || Math.abs(diff) / previousSize < 0.25 ? null : diff;
}

/** Where the history of a source is shown -- repoIDs (a single id, or a list) are which Target(s)' own
 * history to start filtered to, since each one has an independent snapshot store. Omitted, the page
 * itself defaults to every target currently assigned to the source, letting the user narrow it down. */
export const historyUrl = (source, repoIDs) => {
  const ids = repoIDs == null ? [] : Array.isArray(repoIDs) ? repoIDs : [repoIDs];
  return (
    "/snapshots/single-source?" +
    sourceQueryStringParams(source) +
    ids.map((id) => "&repo=" + encodeURIComponent(id)).join("")
  );
};

export function loadDiff(from, to, repoID) {
  return api.get(repoPath(repoID, "/api/v1/snapshots/diff"), { params: { from, to } }).then((r) => r.data);
}

/** The last folder name of a path, e.g. "Downloads" from "/Users/me/Downloads" (trailing slashes and
 * backslashes tolerated); the whole path if it has none. */
export function lastPathSegment(path) {
  return path.replace(/\/+$/, "").split(/[/\\]/).pop() || path;
}
