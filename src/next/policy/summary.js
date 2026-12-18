// What a policy level sets, in one place. The Stored policies list, the template tree and a policy
// editor's tab bar all answer "which sections has this level set, and does it have rules?", so they all
// ask here.
import { SECTIONS } from "./fields";
import { getPath, hasValue } from "./helpers";

/** The Rules chip/tab. Rules are not part of a policy (they live in rules.json), so it is added by hand. */
export const RULES_SECTION = { key: "rules", label: "Rules", id: "rules" };

/** Whether a policy (not what it inherits) sets anything in one editor section. */
export function sectionHasValue(policy, section) {
  return section.fields.some(
    (f) =>
      hasValue(getPath(policy, f.path)) ||
      (f.altPath && hasValue(getPath(policy, f.altPath))) ||
      (f.modePath && hasValue(getPath(policy, f.modePath))) ||
      (f.manualPath && hasValue(getPath(policy, f.manualPath))) ||
      (f.percentPath && hasValue(getPath(policy, f.percentPath))),
  );
}

// A few policy sections have no editor tab yet, so they can't borrow a label from SECTIONS below.
const SECTIONS_WITHOUT_A_TAB_YET = {
  metadataCompression: "Metadata compression",
  splitter: "Splitter",
  osSnapshots: "OS snapshots",
};

// The label and editor tab id for each section, keyed by that section's own field's top-level key, so
// renaming a tab there keeps this in sync. A section without an editor tab yet has no id.
const SECTION_BY_KEY = SECTIONS.reduce(
  (out, s) => {
    const key = s.fields[0]?.path.split(".")[0];
    return key ? { ...out, [key]: { label: s.label, id: s.id } } : out;
  },
  Object.fromEntries(Object.entries(SECTIONS_WITHOUT_A_TAB_YET).map(([k, label]) => [k, { label }])),
);

/**
 * The rules.json bucket a level keeps its rules in. level: "global", "source" (source), "target" (repoId:
 * every source on that target) or "pair" (source on repoId). A pair with no repoId stands for the source on
 * any target.
 */
export function rulesBucket({ level, source = "", repoId }) {
  switch (level) {
    case "global":
      return { source: "", repoId: "" };
    case "source":
      return { source, repoId: "" };
    case "target":
      return { source: "", repoId: repoId || "" };
    default:
      return { source, repoId };
  }
}

/** Whether the rules have anything in that bucket. */
export function hasRules(rules, bucket) {
  return (rules ?? []).some(
    (r) => r.source === bucket.source && (bucket.repoId === undefined || (r.repoId || "") === bucket.repoId),
  );
}

/** The sections a policy sets -- its label and, when it has one, its editor tab id -- then Rules if the
 * bucket has any. Pass no bucket for a level that cannot have rules. */
export function setSections(policy, rules, bucket) {
  const out = Object.entries(policy || {})
    .filter(([, v]) => hasValue(v))
    .map(([k]) => ({ key: k, ...(SECTION_BY_KEY[k] ?? { label: k }) }));
  if (bucket && hasRules(rules, bucket)) {
    out.push(RULES_SECTION);
  }
  return out;
}
