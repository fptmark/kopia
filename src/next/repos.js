import { api } from "./api";
import { POLL, useLoad } from "./hooks";

/** The registry of repositories the server knows about -- not just the one currently connected. */
export const loadRepos = () => api.get("/api/v1/repos").then((r) => r.data.repos || []);

/** The repo registry, plus a lookup from id to display name -- shared by every page that shows a Repo/
 * Target column or filter, so it's fetched once instead of once per such page. Falls back to the bare id
 * if a task or filter names a repo this list doesn't have (not yet loaded, or since removed). */
export function useRepoNames() {
  const state = useLoad(loadRepos, [], { refreshMs: POLL.lazy });
  const repos = state.data ?? [];
  const repoName = (id) => repoNameIn(repos, id);
  return { repos, repoName };
}

/** What to call a repo: its display name, else its id. Takes a registry entry ({id, displayName}) or a source's
 * assignment ({repoId, displayName}). Every place that shows a repo's name goes through this. */
export const repoLabel = (r) => r.displayName || r.id || r.repoId;

/** The label of the repo with this id in a registry list; the bare id if the list lacks it (not yet loaded,
 * or since removed). */
export function repoNameIn(repos, id) {
  const r = repos?.find((x) => (x.id ?? x.repoId) === id);
  return r ? repoLabel(r) : id;
}

/** Registers an already-existing repository.config and connects it. Never creates new storage. */
export const addRepo = (req) => api.post("/api/v1/repos", req).then((r) => r.data);

/** Unregisters and disconnects a repo. With deleteData, also permanently deletes every blob in its
 * storage first (requires the repo be connected) -- without it, nothing stored is touched. */
export const removeRepo = (id, deleteData) =>
  api.delete(`/api/v1/repos/${encodeURIComponent(id)}` + (deleteData ? "?deleteData=true" : ""));

/** Renames an already-registered repo's display name. Id and config file can't be changed this way. */
export const updateRepo = (id, displayName) =>
  api.patch(`/api/v1/repos/${encodeURIComponent(id)}`, { displayName }).then((r) => r.data);

/**
 * Sets or clears a repo's stall-timeout override: how long a Snapshot/Verify/Maintenance task against it
 * may go with no single storage operation completing before the server cancels it on its own. seconds = 0
 * clears the override (fall back to the default for this repo's storage type, e.g. longer for S3/B2/GCS/
 * Azure than for a local disk or LAN NAS -- see loadRepos' effectiveStallTimeoutSeconds).
 */
export const updateRepoStallTimeout = (id, displayName, seconds) =>
  api
    .patch(`/api/v1/repos/${encodeURIComponent(id)}`, { displayName, stallTimeoutSeconds: seconds })
    .then((r) => r.data);

/** True if a repository already exists in the given storage, false if it's not yet initialized. */
export const checkRepoExists = (storage) =>
  api.post("/api/v1/repo/exists", { storage }).then(
    () => true,
    (e) => {
      if (e?.response?.data?.code === "NOT_INITIALIZED") return false;
      throw e;
    },
  );

/** The hash/encryption/ECC/splitter algorithms available for creating a new repository. */
/** The hash, encryption, compression... algorithms this server supports -- the same for every Target. */
export const repoAlgorithms = () => api.get("/api/v1/repo/algorithms").then((r) => r.data);

/** Creates or connects a brand-new target under a server-generated id, and connects it. */
export const createTarget = (req) => api.post("/api/v1/repos/create", req).then((r) => r.data);

/** Creates the S3 bucket described by config, so the Add Target dialog can provision brand-new
 * storage without leaving Kopia's UI. Succeeds if the bucket already exists and is owned by these
 * credentials. */
export const createS3Bucket = (config) =>
  api.post("/api/v1/repo/s3/bucket", { storage: { type: "s3", config } }).then((r) => r.data);
