import { sourceQueryStringParams } from "../../utils/policyutil";
import { formatDuration } from "../../utils/duration";
import { api } from "../api";
import { repoPath } from "../repository";
import { formatTimeOfDay } from "./helpers";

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

/** What a schedule snapshots on, for reading: "snap every 4 hr", "snap at 9:30, 21:05", "snap by cron"; empty when
 * nothing runs on its own. Several kinds set together read "snap every 4 hr, at 9:30". */
export function scheduleText(p) {
  const s = p || {};
  const parts = [];
  if ((s.intervalSeconds || 0) > 0) {
    parts.push("every " + formatDuration(s.intervalSeconds).replace(/^1 days$/, "1 day"));
  }
  if ((s.timeOfDay || []).length > 0) {
    parts.push("at " + s.timeOfDay.map(formatTimeOfDay).join(", "));
  }
  if ((s.cron || []).length > 0) {
    parts.push("by cron");
  }
  return parts.length ? "snap " + parts.join(", ") : "";
}

/** The fully resolved (parent-merged) policy in effect for one source on one target -- what will actually
 * run, not just what's explicitly defined there (which may be nothing at all, relying entirely on that
 * target's own global policy). Its use is checking a just-added target's resolved scheduling right
 * after creation, to warn if nothing will ever run automatically -- strip
 * maxParallelSnapshots here regardless, since it's only valid at global/user@host/@host scope and nothing
 * sane could do with a per-path copy of it anyway. */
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
