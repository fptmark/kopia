// Policy templates: Global, one per source folder, one per target. A template changes nothing on a target
// until it is generated (when a source is added there) or propagated.
import { api } from "./api";

const url = (level, key) =>
  "/api/v1/policy-templates?level=" + encodeURIComponent(level) + "&key=" + encodeURIComponent(key);

/** {policy, targets: [{source, repoId}]} -- targets are what propagating this template would update. */
export function loadTemplate(level, key = "") {
  return api.get(url(level, key)).then((r) => r.data);
}

export function saveTemplate(level, key, policy) {
  return api.put(url(level, key), policy).then((r) => r.data);
}

export function propagateTemplate(level, key = "") {
  return api.post("/api/v1/policy-templates/propagate", { level, key }).then((r) => r.data.results ?? []);
}

export function templateURL(level, key = "", section = "") {
  return (
    "/policies/template?level=" +
    level +
    (key ? "&key=" + encodeURIComponent(key) : "") +
    (section ? "&section=" + section : "")
  );
}
