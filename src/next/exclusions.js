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

/**
 * Adds one Exclude/Include rule at a given level ("global", "source" or "target"). repoID is required, and
 * used to alias the request to that repo, only for level "target" -- the server derives the rule's own
 * RepoID from the URL alias, never from the body (see resolveLevel on the server).
 */
export function addRule({ level, source, pattern, type, note }, repoID) {
  return api
    .post(repoPath(repoID, "/api/v1/exclusions"), {
      rules: [{ level, source, pattern, type, note }],
      addedBy: "manual",
    })
    .then((r) => r.data);
}

/**
 * Seeds (or re-seeds) one (source, target) pair's real Backup Rules and native policy fields by combining
 * its Global template, that source's own Source template, and that target's own Target template -- most
 * specific wins per field/pattern, each copied row/field tagged with which template it came from so a
 * later Propagate can tell templated content apart from what's since been hand-edited. Safe to call again
 * on an already-generated pair: it re-applies every template's current content in place of what it
 * contributed last time, same as a from-scratch seed. Used by AssignReposDialog in place of the old
 * "copy policy from another target" picker, which depended on some other target happening to already be
 * configured the way you wanted.
 */
export function generateSTPolicy(source, repoID) {
  return api
    .post(repoPath(repoID, "/api/v1/policy-templates/generate") + "?source=" + encodeURIComponent(source), {})
    .then((r) => r.data);
}

/**
 * Rewrites a rule's pattern and/or Exclude<->Include type in place; omitting type keeps the rule's current
 * one. repoID must be given, and the request aliased to it, only when editing a Target-scoped rule (its own
 * RepoID) -- editing a Global/Source-scoped rule needs no alias.
 */
export function editRule(id, { pattern, type }, repoID) {
  return api
    .put(repoPath(repoID, `/api/v1/exclusions/${encodeURIComponent(id)}`), { pattern, type })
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

/** Changes whether a bucket appends its upstream's resolved rows, and re-applies. A Target bucket's change
 * is aliased to its own repo (the server writes through rc.rep for that one); a Source bucket's is not
 * (it fans out to every repo the source is assigned to instead). */
export function setRespectsUpstream(source, repoId, respectsUpstream) {
  return api
    .put(repoPath(repoId, "/api/v1/exclusions/respect-upstream"), { source, repoId, respectsUpstream })
    .then((r) => r.data);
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
 * Mirrors the server's resolveEffectiveRules/resolveBucket exactly: the upstream bucket's resolved rows
 * (recursively global, then source), followed by this bucket's own rows -- own rows last, so they are the
 * ones a sequential, last-match-wins evaluation actually honors. Each row is tagged with which bucket it
 * came from, for shadowWarning below. repoId "" resolves the Source bucket (no Target tier).
 */
export function resolveEffectiveSequence(rules, source, repoId, { sourceRespects = true, targetRespects = true } = {}) {
  const global = ownRows(rules, "", "").map((r) => ({ ...r, origin: "global" }));
  if (!source) {
    return global;
  }

  const sourceOwn = ownRows(rules, source, "").map((r) => ({ ...r, origin: "source" }));
  const sourceSeq = sourceRespects ? [...global, ...sourceOwn] : sourceOwn;
  if (!repoId) {
    return sourceSeq;
  }

  const targetOwn = ownRows(rules, source, repoId).map((r) => ({ ...r, origin: "target" }));
  return targetRespects ? [...sourceSeq, ...targetOwn] : targetOwn;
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
        const originLabel = later.origin === "global" ? "Global" : "Source";
        return `Overridden -- ${originLabel} also excludes ${later.pattern === "*" ? "everything" : later.pattern}.`;
      }
    }
  }

  return null;
}
