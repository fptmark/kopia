// The exclusion rules API, and what a pattern means in words.
import { api } from "./api";
import { repoPath } from "./repository";

/** Backslash-escapes wcmatch's wildcard characters (\, *, ?, [) in a real file or folder name, so a pattern
 * built from it always matches that literal name -- never a wildcard a name like "[Gmail].mbox" or "a*b"
 * would otherwise spell by accident. Mirrors internal/exclusion.EscapeLiteral on the server; / is left alone
 * since a real path's own separators should still separate. */
export function escapeLiteral(s) {
  return String(s).replace(/[\\*?[]/g, "\\$&");
}

/** The pattern naming exactly one object by its path below the source ("/Mail/[Gmail].mbox", with a trailing
 * "/" for a folder), escaped so it matches that literal name; "*" (everywhere) when there is no path. */
export function exactPattern(path, isDir = false) {
  if (!path) {
    return "*";
  }
  return "/" + escapeLiteral(path.replace(/^\/+/, "")) + (isDir ? "/" : "");
}

/** The pattern for a folder of this name wherever it appears ("node_modules/"). */
export function folderNamePattern(name) {
  return escapeLiteral(name) + "/";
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

/** What a source's rules come to on a target, set against the policy the target holds. */
export function loadNetRules(repoID, source) {
  return api.get(repoPath(repoID, "/api/v1/exclusions/net"), { params: { source } }).then((r) => r.data);
}

/** What patterns would leave out of the newest snapshot of a source. */
export function previewExclusions(repoID, source, patterns) {
  return api.post(repoPath(repoID, "/api/v1/exclusions/preview"), { source, patterns }).then((r) => r.data);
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

// Rules are one store shared by every Target. Only a Target-level rule names a Target (the request is aliased to it);
// a Global or Source rule belongs to none, so its request names none.
const rulePath = (repoID, path) => (repoID ? repoPath(repoID, path) : path);

/**
 * Adds one Exclude/Include rule at a given level ("global", "source" or "target"). repoID is given, and
 * used to alias the request to that repo, only for level "target" -- the server derives the rule's own
 * RepoID from the URL alias, never from the body (see resolveLevel on the server).
 */
export function addRule({ level, source, pattern, type, note }, repoID) {
  return api
    .post(rulePath(repoID, "/api/v1/exclusions"), {
      rules: [{ level, source, pattern, type, note }],
      addedBy: "manual",
    })
    .then((r) => r.data);
}

/**
 * Rewrites a rule's pattern and/or Exclude<->Include type in place; omitting type keeps the rule's current
 * one. repoID must be given, and the request aliased to it, only when editing a Target-scoped rule (its own
 * RepoID) -- editing a Global/Source-scoped rule needs no alias.
 */
export function editRule(id, { pattern, type }, repoID) {
  return api
    .put(rulePath(repoID, `/api/v1/exclusions/${encodeURIComponent(id)}`), { pattern, type })
    .then((r) => r.data);
}

/** Removes any rule (Exclude, Include or Ignore errors) by id -- one store, one endpoint, regardless of
 * which page created it. No repoID/alias needed: the server finds the rule by id in the one shared store. */
export function removeRule(id) {
  return api.delete(`/api/v1/exclusions/${encodeURIComponent(id)}`).then((r) => r.data);
}

/** Moves a rule up or down within its own bucket's order -- order is load-bearing, so this can change what
 * Kopia actually does even though no pattern changed. No repoID/alias needed, for the same reason as
 * removeRule. */
export function moveRule(id, direction) {
  return api.put(`/api/v1/exclusions/${encodeURIComponent(id)}/move`, { direction }).then((r) => r.data);
}

/** Restores a removed rule, falling back a level server-side if its original scope (a retired source, or a
 * target whose repo assignment was removed) no longer applies. No repoID/alias needed: the server looks up
 * the right bucket itself and pushes to whichever repo that turns out to be. */
export function restoreRemovedRule(id) {
  return api.post(`/api/v1/exclusions/${encodeURIComponent(id)}/restore`, {}).then((r) => r.data);
}

/** Whether a bucket (source "" is Global, which has no upstream and always reports true) appends its
 * upstream's resolved rows. repoId "" means the Source bucket; non-empty names a Target bucket. */
export function loadRespectsUpstream(source, repoId) {
  return api
    .get("/api/v1/exclusions/respect-upstream", { params: { source, repoId } })
    .then((r) => r.data.respectsUpstream);
}

/** This bucket's own Exclude/Include rows (Ignore errors never enters Kopia's policy, so it's excluded from
 * every resolution below), order-sorted. repoId "" matches a Global ("" source) or Source row; non-empty
 * matches a Target row. */
function ownRows(rules, source, repoId) {
  return rules
    .filter((r) => r.type !== "ignore" && r.source === source && (r.repoId || "") === repoId)
    .sort((a, b) => a.order - b.order);
}

/**
 * Mirrors the server's resolveEffectiveRules exactly, weakest first, own rows last so they are the ones a sequential,
 * last-match-wins evaluation honors. Each row is tagged with the bucket it came from, for shadowWarning below.
 * repoId "" resolves the Source bucket (Global, then its own). With a repoId it is a source on a target: Global, then
 * the Source and Target templates it uses (`used`, the {level, key} list loadPair reports as applied), then the rows
 * typed on the pair itself. Nothing is copied: a template edited later is read here at once.
 */
export function resolveEffectiveSequence(
  rules,
  source,
  repoId,
  { sourceRespects = true, targetRespects = true, used = [] } = {},
) {
  const global = ownRows(rules, "", "").map((r) => ({ ...r, origin: "global" }));
  if (!source) {
    return global;
  }

  const sourceOwn = ownRows(rules, source, "").map((r) => ({ ...r, origin: "source" }));
  const sourceSeq = sourceRespects ? [...global, ...sourceOwn] : sourceOwn;
  if (!repoId) {
    return sourceSeq;
  }

  const uses = (level) => used.some((t) => t.level === level);
  let seq = uses("source") ? sourceSeq : global;
  if (uses("target")) {
    seq = [...seq, ...ownRows(rules, "", repoId).map((r) => ({ ...r, origin: "target" }))];
  }

  const pairOwn = ownRows(rules, source, repoId).map((r) => ({ ...r, origin: "pair" }));
  return targetRespects ? [...seq, ...pairOwn] : pairOwn;
}

/**
 * A heuristic preflight warning for one row of an already-resolved sequence (see resolveEffectiveSequence):
 * an exact duplicate of an earlier rule in the same bucket, an Include that can never apply because an
 * earlier non-wildcard Exclude in the same bucket already fully covers it, or a rule a later, more specific
 * bucket overrides outright. Mirrors the prototype's shadowWarning. null when nothing looks wrong.
 */
export function shadowWarning(seq, i) {
  const row = seq[i];

  for (let j = 0; j < i; j++) {
    if (seq[j].origin === row.origin && seq[j].type === row.type && seq[j].pattern === row.pattern) {
      return "Duplicate of an earlier rule -- has no effect.";
    }
  }

  if (row.type === "include") {
    for (let j = 0; j < i; j++) {
      const p = seq[j];
      if (
        p.origin === row.origin &&
        p.type === "exclude" &&
        !hasWildcard(p.pattern) &&
        (row.pattern === p.pattern || row.pattern.startsWith(p.pattern + "/"))
      ) {
        return `Can never apply -- "${p.pattern}" above it is already fully excluded.`;
      }
    }
  }

  if (row.origin !== "global") {
    for (let j = i + 1; j < seq.length; j++) {
      const later = seq[j];
      if (later.origin === row.origin) {
        continue;
      }
      if (later.type === "exclude" && (later.pattern === row.pattern || later.pattern === "*")) {
        const originLabel = { global: "Global", source: "Source", target: "Target", pair: "This policy" }[later.origin];
        return `Overridden -- ${originLabel} also excludes ${later.pattern === "*" ? "everything" : later.pattern}.`;
      }
    }
  }

  return null;
}
