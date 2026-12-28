import { api } from "./api";

/**
 * The address of a repo-scoped route on one Target. There is no default Target: a call that doesn't say which one
 * it is for is a bug, so it fails here instead of quietly reaching some repo.
 */
export const repoPath = (repoID, path) => {
  if (!repoID) {
    throw new Error("No target given for " + path);
  }
  return `/api/v1/repos/${encodeURIComponent(repoID)}${path.slice(7)}`;
};

export const loadRepoStatus = (repoID) => api.get(repoPath(repoID, "/api/v1/repo/status")).then((r) => r.data);
export const disconnectRepo = (repoID) => api.post(repoPath(repoID, "/api/v1/repo/disconnect"), {});
export const setRepoDescription = (description, repoID) =>
  api.post(repoPath(repoID, "/api/v1/repo/description"), { description }).then((r) => r.data);

/** Live vs. pending-deletion bytes, read straight from the content index -- fast enough to call on demand. */
export const loadContentStats = (repoID) => api.get(repoPath(repoID, "/api/v1/repo/content-stats")).then((r) => r.data);

/**
 * The real total of every blob in storage -- the only number that matches what the NAS/cloud provider
 * itself reports as used. Listing blobs is slow, so the server caches the last result and only rescans
 * when asked; this just reads whatever's cached (plus whether a rescan is currently running).
 */
export const loadStorageUsage = (repoID) => api.get(repoPath(repoID, "/api/v1/repo/storage-usage")).then((r) => r.data);

/** Starts a fresh blob-storage scan in the background; poll loadStorageUsage for the result. */
export const refreshStorageUsage = (repoID) =>
  api.get(repoPath(repoID, "/api/v1/repo/storage-usage") + "?refresh=true").then((r) => r.data);

/**
 * How many bytes of real, verified garbage kopia's own full maintenance most recently found in storage --
 * a byproduct of its delete-unreferenced-blobs step, not something computed by this request. There's
 * nothing to trigger here: it only ever updates when a full maintenance cycle runs.
 */
export const loadPendingDelete = (repoID) =>
  api.get(repoPath(repoID, "/api/v1/repo/pending-delete")).then((r) => r.data);

/** The rows of facts shown for a connected repository; a server repository has no storage details. */
export function repoFacts(status) {
  if (status.apiServerURL) {
    return [["Server URL", status.apiServerURL]];
  }
  return [
    ["Config file", status.configFile],
    ["Storage provider", status.storage],
    ["Encryption", status.encryption],
    ["Hash", status.hash],
    ["Splitter", status.splitter],
    ["Repository format", status.formatVersion],
    [
      "Error correction",
      status.eccOverheadPercent > 0 ? `${status.ecc || ""} ${status.eccOverheadPercent}%`.trim() : "Disabled",
    ],
    ["Internal compression", status.supportsContentCompression ? "yes" : "no"],
  ];
}
