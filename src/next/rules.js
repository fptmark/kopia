// The combined Exclude/Ignore status of an object, for the per-object handling control.
import { api } from "./api";

/** Each path's current status: {excluded, excludePattern, excludeRuleIds, excludeExact, ignored,
 * ignoreRuleIds, ignoreExact}, keyed by the path as given. items is [{path, isDir}] -- isDir matters, since
 * a directory and a same-named file can match a pattern differently. */
export function loadRulesStatus(source, items) {
  if (!source || !items.length) {
    return Promise.resolve({});
  }
  return api.post("/api/v1/rules/status", { source, paths: items }).then((r) => {
    const out = {};
    for (const s of r.data.statuses || []) {
      out[s.path] = s;
    }
    return out;
  });
}

/**
 * Checks a candidate pattern about to be added or edited on one mechanism ("exclude" or "ignore") against
 * every other rule that already applies to source (global rules and this source's own, across both
 * stores). The reach test itself never looks at mechanism; only the server's classification of the result
 * does, since Exclude always wins over Ignore errors (an excluded object is never read, so an Ignore rule on
 * it can never fire) and not the other way around:
 * - redundant: an existing rule of the same mechanism already reaches the candidate -- adding/editing to
 *   this pattern does nothing new.
 * - inert: an existing Exclude rule already reaches the candidate, and the candidate is an Ignore rule --
 *   allowed, but it won't do anything until that Exclude rule changes.
 * - makesRedundant / wouldMakeInert: the mirror image -- the candidate, if saved, would do that to one of
 *   these existing rules.
 * excludeId drops one rule (the one being edited) from the comparison, so an unchanged pattern never flags
 * against itself.
 */
export function checkOverlap({ source, pattern, mechanism, kind, excludeId }) {
  return api
    .post("/api/v1/rules/overlap", { source, pattern, mechanism, kind, excludeId })
    .then((r) => r.data);
}
