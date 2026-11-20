// The exclusion rules API, and what a pattern means in words.
import { api } from "./api";

/** Backslash-escapes wcmatch's wildcard characters (\, *, ?, [) in a real file or folder name, so a pattern
 * built from it always matches that literal name -- never a wildcard a name like "[Gmail].mbox" or "a*b"
 * would otherwise spell by accident. Mirrors internal/exclusion.EscapeLiteral on the server; / is left alone
 * since a real path's own separators should still separate. */
export function escapeLiteral(s) {
  return String(s).replace(/[\\*?[]/g, "\\$&");
}

/** Whether a pattern uses glob syntax -- an unescaped *, ? or [ -- as opposed to one that merely contains an
 * escaped (literal) one. Mirrors internal/exclusion.HasWildcard. */
export function hasWildcard(pattern) {
  for (let i = 0; i < pattern.length; i++) {
    if (pattern[i] === "\\") {
      i++; // skip the escaped character, whatever it is
    } else if ("*?[".includes(pattern[i])) {
      return true;
    }
  }
  return false;
}

/**
 * What a pattern matches, from the house rule (internal/exclusion.ToKopiaSyntax on the server, which
 * rewrites a pattern into real gitignore syntax before Kopia ever sees it):
 * - a leading slash: from the root of the snapshot source
 * - anything else, slash in the middle included: any folder or file with that name, at any depth
 * - a trailing slash: folders only
 */
export function describePattern(pattern) {
  const p = String(pattern).trim();
  const foldersOnly = p.endsWith("/");
  const body = foldersOnly ? p.slice(0, -1) : p;
  const anchored = body.startsWith("/");
  const wildcard = hasWildcard(body);

  return {
    anchored,
    foldersOnly,
    wildcard,
    scope: anchored ? "From the source root" : "Any depth",
    what: foldersOnly ? "folders" : "files and folders",
  };
}

/** A pattern is "path style" when it only means something in sources that have that path. */
export function isPathStyle(pattern) {
  return describePattern(pattern).anchored;
}

export function loadExclusions() {
  return api.get("/api/v1/exclusions").then((r) => r.data);
}

/** rules: [{source, pattern, note?}]; addedBy: manual, compare or failed. */
export function addExclusions(rules, addedBy = "manual") {
  return api.post("/api/v1/exclusions", { rules, addedBy }).then((r) => r.data);
}

export function removeExclusion(id) {
  return api.delete("/api/v1/exclusions/" + encodeURIComponent(id)).then((r) => r.data);
}

/** Rewrites an existing rule's pattern in place; id keeps its identity (no remove-then-add). */
export function editExclusion(id, pattern) {
  return api.put("/api/v1/exclusions/" + encodeURIComponent(id), { pattern }).then((r) => r.data);
}

export function loadNetRules(source) {
  return api.get("/api/v1/exclusions/net", { params: { source } }).then((r) => r.data);
}

/** Writes the rules into Kopia's policies; sources limits it, none means everything. */
export function reconcileExclusions(sources) {
  return api.post("/api/v1/exclusions/reconcile", sources ? { sources } : {}).then((r) => r.data);
}

/** What patterns would leave out of the newest snapshot of a source. */
export function previewExclusions(source, patterns) {
  return api.post("/api/v1/exclusions/preview", { source, patterns }).then((r) => r.data);
}

/** Which of these absolute paths a source's rules already leave out: {path: pattern}. */
export function coveredPaths(source, paths) {
  if (!source || !paths.length) {
    return Promise.resolve({});
  }
  return api.post("/api/v1/exclusions/covered", { source, paths }).then((r) => {
    const out = {};
    for (const c of r.data.covered || []) {
      out[c.path] = c.pattern;
    }
    return out;
  });
}
