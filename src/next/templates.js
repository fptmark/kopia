// Policy templates: Global, one per source folder, one per target. A template changes nothing on a target
// until it is generated (when a source is added there) or propagated.
import { api } from "./api";
import { repoNameIn } from "./repos";
import { repoPath } from "./repository";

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

/** The three levels, in the order they apply: a later one beats an earlier one. */
export const LEVELS = ["global", "source", "target"];
export const LEVEL_LABEL = { global: "Global", source: "Source", target: "Target" };

/** A template is named by {level, key}: key is "" for Global, the source path, or the target's id. */
export const sameTemplate = (a, b) => a.level === b.level && (a.key ?? "") === (b.key ?? "");
export const templateId = (t) => t.level + ":" + (t.key ?? "");
export const hasTemplate = (list, t) => list.some((x) => sameTemplate(x, t));

/** What a template is called to a person: "Global", a source's path, or a target's name. */
export function templateName(t, repos) {
  return t.level === "global" ? "Global" : t.level === "source" ? t.key : repoNameIn(repos, t.key);
}

/** The templates a source on a target can use: Global, that source's, that target's. */
export const pairCandidates = (source, repoId) => [
  { level: "global", key: "" },
  { level: "source", key: source },
  { level: "target", key: repoId },
];

/** Every template that exists: [{level, key, pairs: [{source, repoId}]}], Global first. */
export function listTemplates() {
  return api.get("/api/v1/policy-templates/list").then((r) => r.data.templates ?? []);
}

/** Creates a Source or Target template: empty, or (copyFrom = the key of another template of the same level) a copy
 * of that template's settings and rules. */
export function createTemplate(level, key, copyFrom = "") {
  return api
    .post(url(level, key) + (copyFrom ? "&copyFrom=" + encodeURIComponent(copyFrom) : ""), {})
    .then((r) => r.data);
}

/** Whether a template has been created (Global always has). `existing` is what listTemplates returns. */
export const templateExists = (existing, t) => t.level === "global" || existing.some((x) => sameTemplate(x, t));

/** Deletes a Source or Target template, taking it off every pair that uses it. Global cannot be deleted. */
export function deleteTemplate(level, key) {
  return api.delete(url(level, key)).then((r) => r.data);
}

/** Every pair that uses at least one template: [{source, repoId, templates: [{level, key}]}]. */
export function listPairs() {
  return api.get("/api/v1/policy-pairs/list").then((r) => r.data.pairs ?? []);
}

/** One pair: {templates: [{level, key, exists, applied}], fieldOrigins: {path: {level, key}}}. */
export function loadPair(source, repoId) {
  return api
    .get(repoPath(repoId, "/api/v1/policy-pairs") + "?source=" + encodeURIComponent(source))
    .then((r) => r.data);
}

/** Makes a pair use exactly these templates; returns {ruleChanges, policyFields}. */
export function setPairTemplates(source, repoId, templates) {
  return api
    .put(repoPath(repoId, "/api/v1/policy-pairs/templates"), { source, templates: templates.map(refOnly) })
    .then((r) => r.data);
}

/** Re-applies the given templates (all it uses when none) to this one pair. */
export function propagatePair(source, repoId, templates = []) {
  return api
    .post(repoPath(repoId, "/api/v1/policy-pairs/propagate"), { source, templates: templates.map(refOnly) })
    .then((r) => r.data);
}

const refOnly = (t) => ({ level: t.level, key: t.key ?? "" });

export function pairURL(source, repoId, section = "") {
  return (
    "/policies/pair?source=" +
    encodeURIComponent(source) +
    "&repo=" +
    encodeURIComponent(repoId) +
    (section ? "&section=" + section : "")
  );
}

/** The template whose own bucket a rule sits in: Global, a source's, or a target's. */
export const bucketTemplate = (r) =>
  r.source
    ? r.repoId
      ? null
      : { level: "source", key: r.source }
    : r.repoId
      ? { level: "target", key: r.repoId }
      : { level: "global", key: "" };
