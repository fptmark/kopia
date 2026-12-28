import React, { useMemo } from "react";
import { loadHistory, newestFirst, parseSourceString } from "../snapshots";
import { useLoad } from "../hooks";
import { Field, Select } from "../ui";

/**
 * The source and target one snapshot is chosen from. scopes is searchScopes' list; choice is {source, repoId} as the
 * page keeps it (either may be missing or stale). Returns what is really selected: the scope, its target, and the
 * source as {userName, host, path}, all null when there are no snapshots.
 */
export function resolveChoice(scopes, choice) {
  const scope = scopes.find((s) => s.source === choice?.source) ?? scopes[0] ?? null;
  const target = scope?.targets.find((t) => t.repoId === choice?.repoId) ?? scope?.targets[0] ?? null;
  return { scope, target, source: scope ? parseSourceString(scope.source) : null };
}

/** The snapshots of the chosen source on the chosen target, newest first. */
export function useSnapshotList(source, repoId) {
  return useLoad(
    () => loadHistory(source, true, repoId).then((d) => newestFirst(d.snapshots)),
    [source?.path, source?.userName, source?.host, repoId],
    { enabled: !!source && !!repoId },
  );
}

/** Source and Target drop-downs shared by Browse and Mount. */
export function SnapshotPicker({ scopes, choice, onChange }) {
  const { scope, target } = useMemo(() => resolveChoice(scopes, choice), [scopes, choice]);
  const sourceOptions = scopes.map((s) => [s.source, s.path]);
  const targetOptions = (scope?.targets ?? []).map((t) => [t.repoId, t.name]);

  return (
    <div className="nx-row">
      <Field label="Source">
        {(id) => (
          <Select
            id={id}
            value={scope?.source ?? ""}
            options={sourceOptions}
            onChange={(v) => onChange({ source: v, repoId: undefined })}
          />
        )}
      </Field>
      <Field label="Target">
        {(id) => (
          <Select
            id={id}
            value={target?.repoId ?? ""}
            options={targetOptions}
            onChange={(v) => onChange({ source: scope.source, repoId: v })}
          />
        )}
      </Field>
    </div>
  );
}
