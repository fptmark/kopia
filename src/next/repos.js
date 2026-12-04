import { api } from "./api";

/** The registry of repositories the server knows about -- not just the one currently connected. */
export const loadRepos = () => api.get("/api/v1/repos").then((r) => r.data.repos || []);

/** Registers an already-existing repository.config and connects it. Never creates new storage. */
export const addRepo = (req) => api.post("/api/v1/repos", req).then((r) => r.data);

/** Unregisters and disconnects a repo. Never touches that repo's stored data. */
export const removeRepo = (id) => api.delete(`/api/v1/repos/${encodeURIComponent(id)}`);

/** Renames an already-registered repo's display name. Id and config file can't be changed this way. */
export const updateRepo = (id, displayName) =>
  api.patch(`/api/v1/repos/${encodeURIComponent(id)}`, { displayName }).then((r) => r.data);
