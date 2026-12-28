import { api } from "./api";
import { formatPercent } from "./format";
import { repoPath } from "./repository";

/** Queues a read-back of each snapshot. mode: "new" (the data each added), "sample" (percent of the files) or "full".
 * repoID is which Target's snapshots these ids belong to -- each one is its own, independent repository. */
export function verifySnapshots(snapshotIds, mode, percent, repoID) {
  return api.post(repoPath(repoID, "/api/v1/snapshots/verify"), { snapshotIds, mode, percent }).then((r) => r.data);
}

/** What is known about the health of these snapshots: {verifications: [...], running: [...]}. */
export function loadVerifications(snapshotIds, repoID) {
  return api.post(repoPath(repoID, "/api/v1/snapshots/verifications"), { snapshotIds }).then((r) => r.data);
}

/**
 * What is known about the health of snapshots that live on different Targets. targets is [{repoID, snapshotId}];
 * each Target is asked only about its own snapshots and the answers are put together in the shape loadVerifications
 * gives (snapshot ids are unique, so nothing from one Target can be mistaken for another's).
 */
export async function loadVerificationsOf(targets) {
  const byRepo = new Map();
  for (const { repoID, snapshotId } of targets) {
    byRepo.set(repoID, [...(byRepo.get(repoID) ?? []), snapshotId]);
  }
  const answers = await Promise.all([...byRepo].map(([repoID, ids]) => loadVerifications(ids, repoID)));
  return {
    verifications: answers.flatMap((a) => a.verifications ?? []),
    running: answers.flatMap((a) => a.running ?? []),
  };
}

/**
 * Each source's own single latest verification, any mode, whichever snapshot it happened to check --
 * separate from loadVerifications, which only knows about the exact snapshot ids it's given and so can't
 * tell "this source was checked, just not its current snapshot" from "never checked at all." sources are
 * "user@host:path" strings (sourceString).
 */
export function loadSourceVerifications(sources) {
  return api.post("/api/v1/sources/verifications", { sources }).then((r) => r.data);
}

/** One verification and the files that failed in it. */
export function loadVerificationFailures(id, repoID, limit = 2000) {
  return api
    .get(repoPath(repoID, "/api/v1/snapshots/verifications/" + encodeURIComponent(id) + "/failures"), {
      params: { limit },
    })
    .then((r) => r.data);
}

/** Hides these failing verifications of one Target from the health banner until a newer one of the same source and
 * mode replaces them; it does not change the stored result itself (the History page still shows it). */
export function dismissVerifications(ids, repoID) {
  return api.post(repoPath(repoID, "/api/v1/verify/failing/dismiss"), { ids }).then((r) => r.data);
}

/**
 * Groups the answer by snapshot: {[snapshotId]: {latest, running}} where latest is the most recent finished
 * verification, whether the daily check, a snapshot's own check or a manual Verify made it, and running is what
 * is queued or reading now.
 */
export function groupVerifications(data) {
  const out = {};
  const of = (id) => (out[id] ||= { latest: null, running: [] });
  for (const v of data?.verifications || []) {
    const o = of(v.snapshotId);
    if (!o.latest || v.id > o.latest.id) {
      o.latest = v;
    }
  }
  for (const r of data?.running || []) {
    of(r.snapshotId).running.push(r);
  }
  return out;
}

/** What a finished verification covered, in words. */
export function describeCovered(v) {
  if (v.mode === "new") {
    return "the data this snapshot added";
  }
  if (v.mode === "sample") {
    return formatPercent(v.percent) + " of the files";
  }
  return "every file";
}
