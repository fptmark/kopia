// The server's two SQLite databases: what is in them, and the two things that can be done to one.
import { api } from "./api";

/** [{name: "config"|"ops", path, sizeBytes, walBytes, freeBytes, pageSize, pages, schemaVersion, journalMode,
 * tables: [{name, rows}], backup: {path, exists, sizeBytes, modifiedAt}, retentionDays?}] */
export const loadDatabases = () => api.get("/api/v1/databases").then((r) => r.data.databases ?? []);

/** Rewrites a database without its free space; resolves to {beforeBytes, afterBytes}. */
export const compactDatabase = (name) =>
  api.post("/api/v1/databases/compact?db=" + encodeURIComponent(name), {}).then((r) => r.data);

/** Verifies a database end to end; resolves to {problems?: string[]} (none means it is sound). */
export const checkDatabase = (name) =>
  api.post("/api/v1/databases/check?db=" + encodeURIComponent(name), {}).then((r) => r.data);

export const DATABASE_TITLES = {
  config: "Configuration database",
  ops: "Operations database",
};

export const DATABASE_ABOUT = {
  config: "Targets, sources, templates and settings. Small, and what the server cannot work without.",
  ops: "Task history and logs, snapshot results, verifications and notifications. It grows with use and is pruned by age.",
};
