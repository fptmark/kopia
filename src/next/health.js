import { api } from "./api";
import { repoPath } from "./repository";

export const loadHealth = (repoID) => api.get(repoPath(repoID, "/api/v1/verify/status")).then((r) => r.data);
export const runHealthCheck = (repoID) => api.post(repoPath(repoID, "/api/v1/verify/run"), {});
export const dismissChecks = (names) => api.post("/api/v1/verify/checks/dismiss", { names });

/** The failing checks of a health status, in the order the server lists them. */
export function failingChecks(status) {
  return (status?.checks || []).filter((c) => !c.ok);
}

// this check always points at one of status.failingSnapshots; once every one of those is cleared there, a
// failure under this name isn't shown again until a new one actually happens.
const SNAPSHOT_BACKED_CHECKS = new Set(["Snapshot data verifies"]);

/** The failing checks that have no single snapshot to verify (staleness, skipped files, exclusion drift, the
 * two repo-wide checks) and aren't currently dismissed -- one banner row each. */
export function otherFailingChecks(status) {
  return failingChecks(status).filter((c) => !SNAPSHOT_BACKED_CHECKS.has(c.name) && !c.dismissed);
}
