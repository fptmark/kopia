// Each target's local cache: copies of data fetched from the target, kept so the next read is faster.
import { api } from "./api";

/** {caches: [{repoId, name, directory, bytes, contentLimitBytes, metadataLimitBytes,
 *   folders: [{name, label, bytes, files, clearable}]}]} */
export const loadCaches = () => api.get("/api/v1/caches").then((r) => r.data);

/** Empties one target's "contents" (file data) or "metadata" (folder listings) cache; resolves to {freedBytes}. */
export const clearCache = (repoId, part) =>
  api
    .post("/api/v1/caches/clear?repo=" + encodeURIComponent(repoId) + "&part=" + encodeURIComponent(part), {})
    .then((r) => r.data);

export const CACHE_PART_ABOUT = {
  contents:
    "File data, kept only for a mounted snapshot: it is cleared when the last mount is removed and when the server starts. Verify, restore, downloads and maintenance read the target directly.",
  metadata: "Folder listings, so browsing and history stay fast. Rebuilt as folders are opened.",
  indexes: "Where each piece of data lives in the repository. The repository opens against it.",
  "index-blobs": "The index as stored on the target.",
  "blob-list": "A short-lived listing of the target.",
  "own-writes": "What this server wrote recently.",
};

/** Adds up every target's cache: {total, fileData, listings, other}, all in bytes. */
export function cacheTotals(caches) {
  const part = (c, name) => c.folders?.find((f) => f.name === name)?.bytes ?? 0;
  const t = { total: 0, fileData: 0, listings: 0, other: 0 };
  for (const c of caches) {
    t.total += c.bytes ?? 0;
    t.fileData += part(c, "contents");
    t.listings += part(c, "metadata");
  }
  t.other = t.total - t.fileData - t.listings;
  return t;
}
