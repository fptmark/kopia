import React from "react";
import { useLoad } from "../hooks";
import { previewExclusions } from "../exclusions";
import { CountText, PathText, SizeText, StatusBadge } from "./Cells";

/** What a drift pattern actually does right now: previewExclusions tells us whether it matches real
 * content in the target's newest snapshot, which is the only thing that tells a missing rule apart
 * (harmless until applied) from an extra one that's silently excluding something real (risky to just
 * remove) versus one that's dead weight (safe to remove, matches nothing). */
export function PatternVerdict({ result, forMissing }) {
  if (!result || result.error) {
    return null;
  }
  if (result.matches === 0) {
    return (
      <StatusBadge kind={forMissing ? "neutral" : "ok"}>
        {forMissing ? "would match nothing" : "matches nothing here"}
      </StatusBadge>
    );
  }
  return (
    <StatusBadge kind="warning">
      {forMissing ? "would exclude " : "excludes "}
      <CountText n={result.files} /> files, <SizeText bytes={result.bytes} />
    </StatusBadge>
  );
}

function PatternList({ patterns, byPattern, forMissing, label }) {
  if (!patterns?.length) {
    return null;
  }
  return (
    <div className="mt-1">
      <span className="text-muted">{label}</span>
      <ul>
        {patterns.map((p) => (
          <li key={p}>
            <PathText>{p}</PathText> <PatternVerdict result={byPattern[p]} forMissing={forMissing} />
          </li>
        ))}
      </ul>
    </div>
  );
}

/** One drift target, with its missing/extra patterns each annotated with whether they do anything real --
 * one batched previewExclusions call per target (reuses the same preview the Ignores page's "Check what it
 * matches" button already runs one pattern at a time), fetched lazily since this only renders when a human
 * actually opens the details. Global drift has no single source to preview against, so it renders without
 * verdicts -- a plain pattern list is still useful on its own. */
function DriftTarget({ drift }) {
  const patterns = [...(drift.missing ?? []), ...(drift.extra ?? [])];
  const previewable = drift.target !== "global" && patterns.length > 0;
  const preview = useLoad(() => previewExclusions(drift.target, patterns), [drift.target, patterns.join("\u0000")], {
    enabled: previewable,
  });

  const byPattern = {};
  for (const r of preview.data?.results ?? []) {
    byPattern[r.pattern] = r;
  }

  return (
    <li className="mb-3">
      <strong>{drift.target}</strong>
      <PatternList
        patterns={drift.missing}
        byPattern={byPattern}
        forMissing
        label="Missing from the policy (in Ignores, not applied):"
      />
      <PatternList patterns={drift.extra} byPattern={byPattern} label="Extra in the policy (not in Ignores):" />
    </li>
  );
}

/** Renders the server's structured per-target missing/extra pattern lists (VerifyCheck.exclusionDrift, or
 * the Ignores page's own ex.drift) instead of the generic "N missing, M extra" count either page's headline
 * otherwise collapses to -- the actual patterns, and whether each still does anything real, are the only
 * things that explain the drift and let you judge whether Fix is safe. */
export function ExclusionDriftList({ drift }) {
  return (
    <ul className="small nx-exclusion-drift list-unstyled">
      {drift.map((d) => (
        <DriftTarget key={d.target} drift={d} />
      ))}
    </ul>
  );
}
