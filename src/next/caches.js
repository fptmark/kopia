// Each target's local cache: copies of data fetched from the target, kept so the next read is faster.
import { api } from "./api";

/** {caches: [{repoId, name, directory, bytes, contentLimitBytes, metadataLimitBytes,
 *   folders: [{name, label, bytes, files, clearable}]}], unused: {directory, count, bytes}} */
export const loadCaches = () => api.get("/api/v1/caches").then((r) => r.data);

/** Empties one target's "contents" (file data) or "metadata" (folder listings) cache; resolves to {freedBytes}. */
export const clearCache = (repoId, part) =>
  api
    .post("/api/v1/caches/clear?repo=" + encodeURIComponent(repoId) + "&part=" + encodeURIComponent(part), {})
    .then((r) => r.data);

/** Removes the cache folders no target uses; resolves to {freedBytes, removed}. */
export const clearUnusedCaches = () => api.post("/api/v1/caches/clear-unused", {}).then((r) => r.data);

export const CACHE_PART_ABOUT = {
  contents: "File data read from the target. Rebuilt as files are read again.",
  metadata: "Folder listings, so browsing and history stay fast. Rebuilt as folders are opened.",
  indexes: "Where each piece of data lives in the repository. The repository opens against it.",
  "index-blobs": "The index as stored on the target.",
  "blob-list": "A short-lived listing of the target.",
  "own-writes": "What this server wrote recently.",
};
