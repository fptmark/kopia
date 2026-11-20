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
