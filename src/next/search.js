import { api } from "./api";
import { browseSnapshotUrl, browseUrl, objectUrl } from "./browse";
import { POLL, useLoad } from "./hooks";
import { loadRepos, repoLabel } from "./repos";
import { repoPath } from "./repository";
import { sourcePathFromString } from "./snapshots";

const DAY_MS = 24 * 3600 * 1000;
const DAY_PRESETS = [5, 30, 60, 90];

/** The time range of snapshots to search, from what the form says. */
export function searchRange(range, from, to, now = new Date()) {
  if (range === "all") {
    return {};
  }

  if (range === "thisYear") {
    return { from: new Date(now.getFullYear(), 0, 1).toISOString() };
  }

  if (range === "lastYear") {
    return {
      from: new Date(now.getFullYear() - 1, 0, 1).toISOString(),
      to: new Date(now.getFullYear() - 1, 11, 31, 23, 59, 59, 999).toISOString(),
    };
  }

  if (range === "custom") {
    const result = {};
    if (from) {
      result.from = new Date(from + "T00:00:00").toISOString();
    }
    if (to) {
      result.to = new Date(to + "T23:59:59.999").toISOString();
    }
    return result;
  }

  return { from: new Date(now.getTime() - Number(range) * DAY_MS).toISOString() };
}

/**
 * The ranges worth offering for the snapshots that exist: one is left out if no snapshot falls in it, or
 * (for "last N days") if it would add nothing over the shorter one before it.
 * avail is {count, first, last} or null.
 */
export function availableRanges(avail, now = new Date()) {
  const ranges = [];

  if (avail && avail.count > 0) {
    const first = new Date(avail.first).getTime();
    const last = new Date(avail.last).getTime();
    let previousStart = Infinity;

    for (const d of DAY_PRESETS) {
      const start = now.getTime() - d * DAY_MS;
      if (start <= last && (ranges.length === 0 || first < previousStart)) {
        ranges.push({ value: String(d), label: "Last " + d + " days" });
        previousStart = start;
      }
    }

    const overlaps = (r) =>
      (r.from ? new Date(r.from).getTime() : -Infinity) <= last &&
      (r.to ? new Date(r.to).getTime() : Infinity) >= first;

    if (overlaps(searchRange("thisYear", "", "", now))) {
      ranges.push({ value: "thisYear", label: "This year" });
    }
    if (overlaps(searchRange("lastYear", "", "", now))) {
      ranges.push({ value: "lastYear", label: "Last year" });
    }
  }

  ranges.push({ value: "all", label: "All snapshots" }, { value: "custom", label: "Custom range..." });

  return ranges;
}

/** yyyy-mm-dd in local time, as date inputs want it. */
export function dateInputValue(iso) {
  const d = new Date(iso);
  return [d.getFullYear(), String(d.getMonth() + 1).padStart(2, "0"), String(d.getDate()).padStart(2, "0")].join("-");
}

/**
 * A search runs on one Target at a time, so every call but loadSearch/cancelSearch (a search is found by its own
 * id) is told which.
 */
export const loadSearchRange = (repoID) => api.get(repoPath(repoID, "/api/v1/search-range")).then((r) => r.data);
export const startSearch = (body, repoID) => api.post(repoPath(repoID, "/api/v1/search"), body).then((r) => r.data);
export const loadSearch = (id) => api.get("/api/v1/search/" + id).then((r) => r.data);
export const cancelSearch = (id) => api.delete("/api/v1/search/" + id);

/** Every connected target's own range of snapshots, [{repoId, name, range}]: what Search, Browse and Mount choose from. */
export const loadScopeTargets = () =>
  loadRepos().then((repos) =>
    Promise.all(
      repos
        .filter((r) => r.connected !== false)
        .map((r) =>
          loadSearchRange(r.id).then(
            (range) => ({ repoId: r.id, name: repoLabel(r), range }),
            () => ({ repoId: r.id, name: repoLabel(r), range: null }),
          ),
        ),
    ),
  );

/** The key one source on one target is selected under. */
export const scopeKey = (source, repoId) => source + "|" + repoId;

/**
 * What can be searched, from each target's own range: one row per source, with the targets that have snapshots
 * of it. ranges: [{repoId, name, range}] (range as loadSearchRange gives it); a target with none is left out.
 */
export function searchScopes(ranges) {
  const bySource = new Map();
  for (const { repoId, name, range } of ranges) {
    for (const s of range?.sources ?? []) {
      if (!bySource.has(s.source)) {
        bySource.set(s.source, { source: s.source, path: s.path, targets: [] });
      }
      bySource.get(s.source).targets.push({ repoId, name, first: s.first, last: s.last, count: s.count });
    }
  }
  return [...bySource.values()].sort((a, b) => a.path.localeCompare(b.path));
}

/** The key of every source/target pair in scopes. */
export const allScopeKeys = (scopes) => scopes.flatMap((s) => s.targets.map((t) => scopeKey(s.source, t.repoId)));

/** First and last snapshot and the count over the chosen pairs, for offering date ranges that exist. */
export function selectedRange(scopes, selected) {
  const out = { count: 0, first: null, last: null };
  for (const s of scopes) {
    for (const t of s.targets) {
      if (selected.has(scopeKey(s.source, t.repoId))) {
        out.count += t.count;
        out.first = !out.first || t.first < out.first ? t.first : out.first;
        out.last = !out.last || t.last > out.last ? t.last : out.last;
      }
    }
  }
  return out;
}

/**
 * The searches to start for the chosen pairs: one per target, limited to that target's chosen source folders.
 * Returns [{repoId, sourcePaths}].
 */
export function searchPlan(scopes, selected) {
  const byRepo = new Map();
  for (const s of scopes) {
    for (const t of s.targets) {
      if (selected.has(scopeKey(s.source, t.repoId))) {
        if (!byRepo.has(t.repoId)) {
          byRepo.set(t.repoId, []);
        }
        byRepo.get(t.repoId).push(s.path);
      }
    }
  }
  return [...byRepo.entries()].map(([repoId, sourcePaths]) => ({ repoId, sourcePaths }));
}

/**
 * The rows of the results: one per version of a file or folder, with a hit for each snapshot that holds it on
 * each target. The same file on several targets has a different object id on each, so versions are joined by
 * what is the same everywhere: source, path, size and modified time. statuses: [{repoId, results}].
 */
export function resultRows(statuses) {
  const rows = new Map();
  for (const { repoId, results } of statuses) {
    for (const r of results ?? []) {
      const base = [r.source, r.path, r.size, new Date(r.modTime).getTime()].join("\u0000");
      let row = rows.get(base);
      // two different contents of one path on one target are two versions, however alike they look
      if (row && row.hits.some((h) => h.repoId === repoId && h.objectId !== r.objectId)) {
        row = rows.get(base + "\u0000" + r.objectId);
      }
      if (!row) {
        const sourcePath = sourcePathFromString(r.source);
        const dir = r.path.includes("/") ? r.path.slice(0, r.path.lastIndexOf("/")) : "";
        row = {
          key: rows.has(base) ? base + "\u0000" + r.objectId : base,
          name: r.name,
          source: r.source,
          path: r.path,
          dir: dir ? sourcePath.replace(/\/$/, "") + "/" + dir : sourcePath,
          isDir: r.isDir,
          size: r.size,
          modTime: r.modTime,
          hits: [],
        };
        rows.set(row.key, row);
      }
      const snaps = r.snapshots?.length ? r.snapshots : [{ id: "", startTime: r.lastSeen }];
      for (const sn of snaps) {
        row.hits.push({
          repoId,
          source: r.source,
          snapshotId: sn.id,
          startTime: sn.startTime,
          objectId: r.objectId,
        });
      }
    }
  }
  const out = [...rows.values()];
  for (const row of out) {
    row.hits.sort((a, b) => new Date(b.startTime) - new Date(a.startTime));
  }
  return out.sort(
    (a, b) => a.path.localeCompare(b.path) || new Date(b.hits[0].startTime) - new Date(a.hits[0].startTime),
  );
}

/**
 * Where the buttons of one hit go. view: a file is read from its target; browse: a folder opens there; restore;
 * snapshot: the Browse tab with the snapshot the hit was found in chosen (none when the hit doesn't say which).
 */
export function hitLinks(row, hit) {
  return {
    snapshot: hit.snapshotId ? browseSnapshotUrl(hit.source, hit.repoId, hit.snapshotId) : null,
    view: row.isDir ? null : objectUrl(hit.objectId, row.name, hit.repoId),
    browse: row.isDir ? browseUrl(hit.objectId, hit.repoId) : null,
    restore: browseUrl(hit.objectId, hit.repoId, "/restore"),
  };
}

/**
 * Follows the searches started for each chosen target until all are done, and merges what they found.
 * searches: [{repoId, id}]. error is set when the server no longer knows one of them (it was restarted).
 */
export function useSearches(searches) {
  const key = searches.map((s) => s.id).join(",");
  const state = useLoad(
    () => Promise.all(searches.map((s) => loadSearch(s.id).then((st) => ({ ...st, id: s.id, repoId: s.repoId })))),
    [key],
    { enabled: searches.length > 0, refreshMs: POLL.now, until: (list) => list.every((s) => !s.running) },
  );
  const list =
    searches.length && state.data?.length === searches.length && state.data.every((s, i) => s.id === searches[i].id)
      ? state.data
      : null;
  return { list, error: state.error, refresh: state.refresh };
}
