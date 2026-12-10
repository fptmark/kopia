import { loadRepos } from "./repos";
import { api } from "./api";
import { repoPath } from "./repository";

export const loadHealth = (repoID) => api.get(repoPath(repoID, "/api/v1/verify/status")).then((r) => r.data);
export const runHealthCheck = (repoID) => api.post(repoPath(repoID, "/api/v1/verify/run"), {});
export const dismissChecks = (names, repoID) => api.post(repoPath(repoID, "/api/v1/verify/checks/dismiss"), { names });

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

/**
 * Health, across every connected target, not just the legacy/default one -- a problem with a target that
 * isn't the default (e.g. a Snapshot failing against an S3 copy of a source that backs up fine to its other
 * targets) would otherwise never reach the banner at all, since verify/status is itself scoped to one repo.
 * Each returned entry is one connected target's own loadHealth() result, so a check with the same name in
 * two targets stays two separate rows -- see HealthBanner's per-target key.
 */
export function loadHealthAcrossRepos() {
  return loadRepos().then((repos) => {
    const connected = repos.filter((r) => r.connected);

    return Promise.all(
      connected.map((r) => loadHealth(r.id).then((status) => ({ repo: r, status }))),
    );
  });
}
