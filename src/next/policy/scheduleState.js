import { sourceQueryStringParams } from "../../utils/policyutil";
import { api } from "../api";
import { cleanPolicy } from "./helpers";
import { repoPath } from "../repository";

/**
 * Classifies a SchedulingPolicy (the "schedule" field of a SourceStatus, or a Policy's own "scheduling"):
 * "scheduled" -- an interval, times of day, or cron are set, so it runs on its own.
 * "manual" -- deliberately left to run only when started by hand (the policy's own Manual switch).
 * "unscheduled" -- neither: nobody has set anything, so nothing will ever run automatically. Distinct from
 * "manual" because nobody chose this -- it's what a brand-new target's bare default policy looks like.
 */
export function scheduleState(p) {
  const s = p || {};
  if ((s.intervalSeconds || 0) > 0 || (s.timeOfDay || []).length > 0 || (s.cron || []).length > 0) {
    return "scheduled";
  }
  if (s.manual) {
    return "manual";
  }
  return "unscheduled";
}

/** The fully resolved (parent-merged) policy in effect for one source on one target -- what will actually
 * run, not just what's explicitly defined there (which may be nothing at all, relying entirely on that
 * target's own global policy). The only callers of this (AssignReposDialog) go on to write the result back
 * as an explicit per-path policy, where maxParallelSnapshots is rejected outright (it's only valid at
 * global/user@host/@host scope) -- strip it here rather than silently carrying forward a merged value that
 * can never legally be re-saved at this scope. */
export function resolveEffectivePolicy(source, repoID) {
  return api
    .post(repoPath(repoID, "/api/v1/policy/resolve") + "?" + sourceQueryStringParams(source), {
      updates: null,
      numUpcomingSnapshotTimes: 0,
    })
    .then((r) => {
      const effective = { ...r.data.effective };
      if (effective.upload) {
        const { maxParallelSnapshots: _drop, ...upload } = effective.upload;
        effective.upload = upload;
      }
      return effective;
    });
}

const policyUrl = (source, repoID) => repoPath(repoID, "/api/v1/policy") + "?" + sourceQueryStringParams(source);

/** Writes an explicit, source-specific policy for one target -- used to reassign an already-assigned
 * target's policy to a snapshot of another target's effective policy (there's no live link between
 * repositories to reference instead; each is an independent store, so this is a one-time copy). */
export function setPolicy(source, repoID, policy) {
  return api.put(policyUrl(source, repoID), cleanPolicy(policy));
}

/** Clears a target's explicit source-specific policy, falling back to that target's own default
 * (host/user/global) policy -- used when reassigning a target to "Target default". */
export function removePolicy(source, repoID) {
  return api.delete(policyUrl(source, repoID));
}
