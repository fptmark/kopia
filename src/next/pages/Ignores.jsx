import React, { useEffect, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import { errorMessage } from "../api";
import { useLoad } from "../hooks";
import {
  addExclusions,
  describePattern,
  editExclusion,
  isPathStyle,
  loadExclusions,
  loadNetRules,
  previewExclusions,
  reconcileExclusions,
  removeExclusion,
} from "../exclusions";
import { checkOverlap } from "../rules";
import {
  EXPIRY_CHOICES,
  KIND_LABELS,
  addIgnoredError,
  editIgnoredError,
  listIgnoredErrors,
  removeIgnoredError,
} from "../../utils/ignoredErrors";
import { formatDateTime, formatCount, includesText } from "../format";
import {
  ConfirmDialog,
  CountText,
  DataTable,
  DateTimeText,
  ExclusionDriftList,
  Loaded,
  Notice,
  Page,
  Panel,
  PathText,
  PatternVerdict,
  SearchBox,
  SizeText,
  StatusBadge,
  TabNav,
  Toolbar,
} from "../ui";

/** How a pattern's scope/depth/folders-only reading explains itself, in words -- shared by both mechanisms,
 * since Ignore errors uses the exact same pattern syntax Exclude does. */
export function PatternKind({ pattern }) {
  const d = describePattern(pattern);
  return (
    <span title={`Matches ${d.what}${d.anchored ? " starting at the root of the snapshot source" : " at any depth"}`}>
      {d.scope}
      <span className="nx-muted">, {d.foldersOnly ? "folders only" : "files and folders"}</span>
    </span>
  );
}

/** Plain-language summary of drift, no counts -- mirrors the server's own exclusionDriftHeadline so the
 * health banner and this page read the same way; the real counts and patterns live in ExclusionDriftList. */
function driftHeadline(drift) {
  if (drift.length === 1) {
    const target = drift[0].target;
    return target === "global"
      ? "The global policy doesn't match the Ignores rules."
      : `${target}'s backup policy doesn't match its Ignores rules.`;
  }
  return `${drift.length} policies don't match their Ignores rules.`;
}

function MechanismBadge({ mechanism }) {
  return mechanism === "exclude" ? (
    <StatusBadge kind="warning">Excluded</StatusBadge>
  ) : (
    <StatusBadge kind="info">Errors ignored</StatusBadge>
  );
}

function AddedCell({ rule }) {
  if (!rule.addedAt) {
    return <span className="nx-muted">before tracking</span>;
  }
  return <DateTimeText value={rule.addedAt} />;
}

/** What a pattern would leave out of the newest snapshot of a source: counts, and the biggest matches.
 * Exclude-only -- an Ignore rule is never written into a Kopia policy, so there is nothing to preview. */
function PreviewResult({ result, snapshot }) {
  if (result.error) {
    return <Notice kind="error">{result.error}</Notice>;
  }
  if (result.matches === 0) {
    return (
      <Notice kind="warning">
        <PathText>{result.pattern}</PathText> matches nothing in the newest snapshot
        {snapshot ? ` (${formatDateTime(snapshot.startTime)})` : ""}. Check the spelling, or that it is meant for a
        source that has it.
      </Notice>
    );
  }
  return (
    <div>
      <Notice kind="info">
        <PathText>{result.pattern}</PathText> would leave out {formatCount(result.matches)}{" "}
        {result.matches === 1 ? "item" : "items"}: <CountText n={result.files} /> files,{" "}
        <SizeText bytes={result.bytes} /> in the newest snapshot. Earlier snapshots keep their copies until retention
        removes them.
      </Notice>
      <DataTable
        label="biggest matches"
        data={result.top}
        getRowId={(r) => r.path}
        footer={false}
        columns={[
          {
            id: "path",
            header: "Biggest matches",
            accessor: (r) => r.path,
            cell: (r) => <PathText dir={r.isDir}>{r.path}</PathText>,
          },
          {
            id: "size",
            header: "Size",
            align: "end",
            accessor: (r) => r.size,
            cell: (r) => <SizeText bytes={r.size} />,
          },
          {
            id: "files",
            header: "Files",
            align: "end",
            accessor: (r) => r.files,
            cell: (r) => (r.isDir ? <CountText n={r.files} /> : ""),
          },
        ]}
      />
    </div>
  );
}

/** Debounced overlap check for a candidate pattern on one mechanism; null while nothing has been checked
 * yet, or once the pattern is empty. excludeId drops the rule being edited from the comparison. */
function useOverlapCheck({ source, pattern, mechanism, kind, excludeId, enabled }) {
  const [overlap, setOverlap] = useState(null);

  useEffect(() => {
    if (!enabled || !pattern) {
      setOverlap(null);
      return;
    }
    const t = setTimeout(() => {
      checkOverlap({ source, pattern, mechanism, kind, excludeId })
        .then(setOverlap)
        .catch(() => setOverlap(null));
    }, 400);
    return () => clearTimeout(t);
  }, [source, pattern, mechanism, kind, excludeId, enabled]);

  return [overlap, setOverlap];
}

/** Drops one now-removed rule from a held overlap result, so its note and "Remove it" button disappear the
 * moment the removal succeeds instead of waiting for the pattern to change again and re-trigger the
 * debounced recheck above. */
function withoutOverlapRule(overlap, id) {
  if (!overlap) {
    return overlap;
  }
  return {
    ...overlap,
    makesRedundant: overlap.makesRedundant.filter((r) => r.id !== id),
    wouldMakeInert: overlap.wouldMakeInert.filter((r) => r.id !== id),
  };
}

/** The result of a checkOverlap call, shown under a pattern field. A redundant match blocks saving (the
 * caller disables its submit button); every other case is informational: Exclude always wins over Ignore
 * errors (an excluded object is never read, so an Ignore rule on it can never fire), never the other way
 * around, so only an Exclude-reaches-Ignore pairing shows as "inert" -- the reverse never flags at all. */
function OverlapNotice({ overlap, onRemove }) {
  if (!overlap) {
    return null;
  }

  const verb = (r) => (r.mechanism === "exclude" ? "excluded" : "has its errors ignored");

  if (overlap.redundant.length > 0) {
    const r = overlap.redundant[0];
    return (
      <Notice kind="warning" data-testid="overlap-redundant">
        Already {verb(r)} by <PathText>{r.pattern}</PathText> -- adding this does nothing new.
      </Notice>
    );
  }

  const notes = [];

  if (overlap.inert.length > 0) {
    const r = overlap.inert[0];
    notes.push(
      <Notice key="inert" kind="info" data-testid="overlap-inert">
        Already excluded by <PathText>{r.pattern}</PathText> -- this won't do anything until that changes.
      </Notice>,
    );
  }

  for (const r of overlap.makesRedundant) {
    notes.push(
      <Notice key={"redundant-" + r.id} kind="info" data-testid="overlap-affects">
        This would make <PathText>{r.pattern}</PathText> unnecessary.{" "}
        <Button size="sm" variant="secondary" onClick={() => onRemove(r)}>
          Remove it
        </Button>
      </Notice>,
    );
  }

  for (const r of overlap.wouldMakeInert) {
    notes.push(
      <Notice key={"inert-" + r.id} kind="info" data-testid="overlap-affects">
        This would make <PathText>{r.pattern}</PathText> stop doing anything.{" "}
        <Button size="sm" variant="secondary" onClick={() => onRemove(r)}>
          Remove it
        </Button>
      </Notice>,
    );
  }

  return notes.length > 0 ? <>{notes}</> : null;
}

/** One shared Add form for both mechanisms: a Mechanism radio, the pattern field they both read the same
 * way, and the one addition each side has no equivalent for (Ignore's error kind and expiry; Exclude's
 * Kopia-policy preview). source is "" for a global rule. */
function AddRuleForm({ source, sources, onAdded, onRemoveAffected, label }) {
  const [mechanism, setMechanism] = useState("exclude");
  const [pattern, setPattern] = useState("");
  const [against, setAgainst] = useState("");
  const [kind, setKind] = useState("");
  const [days, setDays] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [preview, setPreview] = useState(null);

  const previewSource = source || against || sources[0]?.path || "";
  const trimmed = pattern.trim();
  const [overlap, setOverlap] = useOverlapCheck({ source, pattern: trimmed, mechanism, kind, enabled: !!trimmed });
  const blocked = overlap ? overlap.redundant.length > 0 : false;
  const removeAffected = (r) =>
    Promise.resolve(onRemoveAffected(r))
      .then(() => setOverlap((o) => withoutOverlapRule(o, r.id)))
      .catch(() => {});

  const check = () => {
    setBusy(true);
    setError("");
    previewExclusions(previewSource, [trimmed])
      .then((r) => setPreview({ result: r.results[0], snapshot: r.snapshot, partial: r.partial }))
      .catch((e) => {
        setPreview(null);
        setError(errorMessage(e));
      })
      .finally(() => setBusy(false));
  };

  const add = (e) => {
    e.preventDefault();
    if (!trimmed || blocked) {
      return;
    }
    setBusy(true);
    setError("");

    const action =
      mechanism === "exclude"
        ? addExclusions([{ source, pattern: trimmed }], "manual")
        : addIgnoredError({ source, pattern: trimmed, kind, expiresDays: days });

    action
      .then((r) => {
        setPattern("");
        setPreview(null);
        onAdded(mechanism, trimmed, r);
      })
      .catch((err) => setError(errorMessage(err)))
      .finally(() => setBusy(false));
  };

  return (
    <div>
      <Form onSubmit={add}>
        <Toolbar>
          <Toolbar.Group label={label} grow>
            <Form.Check
              inline
              type="radio"
              name="add-mechanism"
              id="add-mechanism-excl"
              label="Exclude"
              checked={mechanism === "exclude"}
              onChange={() => setMechanism("exclude")}
            />
            <Form.Check
              inline
              type="radio"
              name="add-mechanism"
              id="add-mechanism-ign"
              label="Ignore errors"
              checked={mechanism === "ignore"}
              onChange={() => setMechanism("ignore")}
            />
            <Form.Control
              size="sm"
              className="nx-search"
              placeholder="node_modules/   or   Projects/**/build/   or   *.tmp"
              aria-label="Pattern"
              value={pattern}
              onChange={(e) => {
                setPattern(e.target.value);
                setPreview(null);
              }}
            />
            {mechanism === "ignore" && (
              <>
                <Form.Select size="sm" aria-label="Error kind" value={kind} onChange={(e) => setKind(e.target.value)}>
                  <option value="">any kind</option>
                  {Object.keys(KIND_LABELS).map((k) => (
                    <option key={k} value={k}>
                      {KIND_LABELS[k]}
                    </option>
                  ))}
                </Form.Select>
                <Form.Select
                  size="sm"
                  aria-label="Ignore for"
                  value={days}
                  onChange={(e) => setDays(Number(e.target.value))}
                >
                  {EXPIRY_CHOICES.map((c) => (
                    <option key={c.days} value={c.days}>
                      {c.label}
                    </option>
                  ))}
                </Form.Select>
              </>
            )}
            {mechanism === "exclude" && !source && sources.length > 0 && (
              <Form.Select
                size="sm"
                aria-label="Check against"
                value={against || sources[0].path}
                onChange={(e) => setAgainst(e.target.value)}
              >
                {sources.map((s) => (
                  <option key={s.path} value={s.path}>
                    check against {s.path}
                  </option>
                ))}
              </Form.Select>
            )}
            {mechanism === "exclude" && (
              <Button size="sm" variant="secondary" disabled={!trimmed || busy || !previewSource} onClick={check}>
                Check what it matches
              </Button>
            )}
            <Button size="sm" variant="primary" type="submit" disabled={!trimmed || busy || blocked}>
              Add rule
            </Button>
          </Toolbar.Group>
        </Toolbar>
      </Form>
      {trimmed && (
        <div className="nx-help" data-testid="pattern-hint">
          <PatternKind pattern={trimmed} />
          {mechanism === "exclude" && !source && isPathStyle(trimmed) && (
            <span>
              <StatusBadge kind="warning">path style</StatusBadge> only does anything in sources that have this path
            </span>
          )}
        </div>
      )}
      <OverlapNotice overlap={overlap} onRemove={removeAffected} />
      {error && <Notice kind="error">{error}</Notice>}
      {preview && (
        <>
          {preview.partial && <Notice kind="warning">Stopped at the time limit; the counts are at least this.</Notice>}
          <PreviewResult result={preview.result} snapshot={preview.snapshot} />
        </>
      )}
    </div>
  );
}

/** Edits an existing rule's pattern, and for Ignore errors, its kind and expiry, in place. The mechanism
 * itself can also be switched here: there is no in-place "change mechanism" to ask the server for (Exclude
 * and Ignore errors are different stores with different ID spaces), so switching adds a new rule on the
 * other mechanism first, then removes this one -- but from the user's side it's still one Save. Source
 * stays fixed either way; re-homing a rule to a different source is still a remove-then-add the user does
 * themselves. onSaved optionally takes {kind, text} to show something other than the default "Saved"
 * message -- used when the switch half-completes (added, but the old rule couldn't be removed). */
function EditRuleDialog({ rule, onClose, onSaved, onRemoveAffected }) {
  const [mechanism, setMechanism] = useState(rule.mechanism);
  const [pattern, setPattern] = useState(rule.pattern);
  const [kind, setKind] = useState(rule.kind || "");
  // picking a duration always restarts it from now; defaulting to 30 when a rule already has an expiry
  // (or when switching in from Exclude, which has no notion of expiry at all) just avoids accidentally
  // making it permanent by leaving this control untouched.
  const [days, setDays] = useState(rule.expires ? 30 : 0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const switching = mechanism !== rule.mechanism;
  const trimmed = pattern.trim();
  const [overlap, setOverlap] = useOverlapCheck({
    source: rule.source,
    pattern: trimmed,
    mechanism,
    kind,
    excludeId: rule.id,
    enabled: !!trimmed,
  });
  const blocked = overlap ? overlap.redundant.length > 0 : false;
  const removeAffected = (r) =>
    Promise.resolve(onRemoveAffected(r))
      .then(() => setOverlap((o) => withoutOverlapRule(o, r.id)))
      .catch(() => {});

  const save = () => {
    if (!trimmed || blocked) {
      return;
    }
    setBusy(true);
    setError("");

    if (!switching) {
      const action =
        mechanism === "exclude"
          ? editExclusion(rule.id, trimmed)
          : editIgnoredError(rule.id, { pattern: trimmed, kind, expiresDays: days });

      action
        .then(() => onSaved())
        .catch((e) => {
          setBusy(false);
          setError("Not saved: " + errorMessage(e));
        });
      return;
    }

    // Switching mechanism: add the new rule first, so a failure here leaves the old one untouched; only
    // once that succeeds remove the old one. If the remove fails, the switch still mostly worked -- the
    // new rule exists -- so that's reported as a distinct warning, not a plain failure, and the dialog
    // still closes rather than leaving the user stuck re-submitting an add that already went through.
    const addNew =
      mechanism === "exclude"
        ? addExclusions([{ source: rule.source, pattern: trimmed }], "manual")
        : addIgnoredError({ source: rule.source, pattern: trimmed, kind, expiresDays: days });
    const removeOld = () => (rule.mechanism === "exclude" ? removeExclusion(rule.id) : removeIgnoredError(rule.id));

    addNew
      .then(() =>
        removeOld()
          .then(() => onSaved())
          .catch((e) =>
            onSaved({
              kind: "warning",
              text: `Switched ${trimmed} to ${mechanism === "exclude" ? "Exclude" : "Ignore errors"}, but the old rule could not be removed and is still in place: ${errorMessage(e)}`,
            }),
          ),
      )
      .catch((e) => {
        setBusy(false);
        setError("Not saved: " + errorMessage(e));
      });
  };

  return (
    <ConfirmDialog
      show
      title="Edit rule"
      confirmLabel="Save"
      busy={busy}
      disabled={!trimmed || blocked}
      onCancel={onClose}
      onConfirm={save}
      data-testid="edit-rule-dialog"
    >
      <div className="nx-help">
        {rule.source ? <PathText>{rule.source}</PathText> : <StatusBadge kind="info">Everything</StatusBadge>}
      </div>
      <Form.Group className="nx-row">
        <Form.Check
          inline
          type="radio"
          name="edit-mechanism"
          id="edit-mechanism-excl"
          label="Exclude"
          checked={mechanism === "exclude"}
          onChange={() => setMechanism("exclude")}
        />
        <Form.Check
          inline
          type="radio"
          name="edit-mechanism"
          id="edit-mechanism-ign"
          label="Ignore errors"
          checked={mechanism === "ignore"}
          onChange={() => setMechanism("ignore")}
        />
      </Form.Group>
      <Form.Group>
        <Form.Label>Pattern</Form.Label>
        <Form.Control size="sm" aria-label="Pattern" value={pattern} onChange={(e) => setPattern(e.target.value)} />
      </Form.Group>
      {trimmed && (
        <div className="nx-help" data-testid="pattern-hint">
          <PatternKind pattern={trimmed} />
        </div>
      )}
      {mechanism === "ignore" && (
        <Form.Group className="nx-row">
          <Form.Label>Error kind</Form.Label>
          <Form.Select size="sm" style={{ width: "auto" }} aria-label="Error kind" value={kind} onChange={(e) => setKind(e.target.value)}>
            <option value="">any kind</option>
            {Object.keys(KIND_LABELS).map((k) => (
              <option key={k} value={k}>
                {KIND_LABELS[k]}
              </option>
            ))}
          </Form.Select>
          <Form.Label>Ignore for</Form.Label>
          <Form.Select
            size="sm"
            style={{ width: "auto" }}
            aria-label="Ignore for"
            value={days}
            onChange={(e) => setDays(Number(e.target.value))}
          >
            {EXPIRY_CHOICES.map((c) => (
              <option key={c.days} value={c.days}>
                {c.label}
              </option>
            ))}
          </Form.Select>
        </Form.Group>
      )}
      {switching && (
        <div className="nx-help" data-testid="switch-hint">
          {mechanism === "exclude"
            ? "Excluded items are never read -- the next snapshot leaves them out entirely."
            : "Errors matching this pattern stop being reported, but the item is still read and saved."}
        </div>
      )}
      <OverlapNotice overlap={overlap} onRemove={removeAffected} />
      {error && <Notice kind="error">{error}</Notice>}
    </ConfirmDialog>
  );
}

const PATTERN_COLUMN = {
  id: "pattern",
  header: "Pattern",
  accessor: (r) => r.pattern,
  cell: (r) => <PathText>{r.pattern}</PathText>,
};
const MECHANISM_COLUMN = {
  id: "mechanism",
  header: "Handling",
  accessor: (r) => r.mechanism,
  cell: (r) => <MechanismBadge mechanism={r.mechanism} />,
};
const KIND_COLUMN = {
  id: "kind",
  header: "Matches",
  accessor: (r) => describePattern(r.pattern).scope,
  cell: (r) => <PatternKind pattern={r.pattern} />,
};
const ERROR_KIND_COLUMN = {
  id: "errorKind",
  header: "Error",
  accessor: (r) => r.kind || "",
  cell: (r) => (r.mechanism !== "ignore" ? <span className="nx-muted">—</span> : r.kind ? KIND_LABELS[r.kind] || r.kind : "any"),
};
const UNTIL_COLUMN = {
  id: "until",
  header: "Until",
  accessor: (r) => (r.mechanism === "ignore" ? r.expires || "9999" : ""),
  cell: (r) => {
    if (r.mechanism !== "ignore") {
      return <span className="nx-muted">—</span>;
    }
    if (!r.expires) {
      return "Never";
    }
    if (r.expired) {
      return <StatusBadge kind="neutral">expired</StatusBadge>;
    }
    return <DateTimeText value={r.expires} />;
  },
};
const ADDED_COLUMN = {
  id: "added",
  header: "Added",
  accessor: (r) => r.addedAt || "",
  cell: (r) => <AddedCell rule={r} />,
};

/** The exclude-mechanism patterns among `rules`, previewed against `matchSource` in one batched call --
 * an Ignore errors rule never excludes anything, so there's nothing to preview for it. */
function useMatchesHere(rules, matchSource) {
  const patterns = useMemo(
    () => rules.filter((r) => !r.mechanism || r.mechanism === "exclude").map((r) => r.pattern),
    [rules],
  );
  const preview = useLoad(() => previewExclusions(matchSource, patterns), [matchSource, patterns.join("\u0000")], {
    enabled: !!matchSource && patterns.length > 0,
  });

  return useMemo(() => {
    const byPattern = {};
    for (const r of preview.data?.results ?? []) {
      byPattern[r.pattern] = r;
    }
    return byPattern;
  }, [preview.data]);
}

function matchesHereColumn(byPattern) {
  return {
    id: "matchesHere",
    header: "Matches here",
    cell: (r) =>
      r.mechanism !== "exclude" ? <span className="nx-muted">—</span> : <PatternVerdict result={byPattern[r.pattern]} />,
  };
}

function RulesTable({ rules, showSource, matchSource, onEdit, onRemove, emptyText }) {
  const [filter, setFilter] = useState("");
  const rows = useMemo(() => rules.filter((r) => includesText(r.pattern + " " + r.source, filter)), [rules, filter]);
  const byPattern = useMatchesHere(rules, matchSource);

  const columns = [
    PATTERN_COLUMN,
    MECHANISM_COLUMN,
    KIND_COLUMN,
    ERROR_KIND_COLUMN,
    UNTIL_COLUMN,
    ...(showSource
      ? [
          {
            id: "source",
            header: "Applies to",
            accessor: (r) => r.source || "",
            cell: (r) =>
              r.source ? <PathText>{r.source}</PathText> : <StatusBadge kind="info">Everything</StatusBadge>,
          },
        ]
      : []),
    ...(matchSource ? [matchesHereColumn(byPattern)] : []),
    ADDED_COLUMN,
    {
      id: "actions",
      header: "",
      align: "end",
      cell: (r) => (
        <span className="nx-inline">
          <Button size="sm" variant="secondary" aria-label={"Edit " + r.pattern} onClick={() => onEdit(r)}>
            Edit
          </Button>
          <Button size="sm" variant="secondary" aria-label={"Remove " + r.pattern} onClick={() => onRemove(r)}>
            Remove
          </Button>
        </span>
      ),
    },
  ];

  return (
    <>
      <Toolbar>
        <Toolbar.Group label="Filter" grow>
          <SearchBox value={filter} onChange={setFilter} placeholder="Filter rules" />
        </Toolbar.Group>
      </Toolbar>
      <DataTable
        label="rules"
        data={rows}
        columns={columns}
        getRowId={(r) => r.mechanism + ":" + r.id}
        initialSort={{ id: "pattern", desc: false }}
        emptyText={emptyText}
      />
    </>
  );
}

function NetRules({ sources }) {
  const [source, setSource] = useState(sources[0]?.path ?? "");
  const state = useLoad(() => loadNetRules(source), [source], { enabled: !!source });
  const byPattern = useMatchesHere(state.data?.rules ?? [], source);

  if (sources.length === 0) {
    return <Notice kind="info">No snapshot sources yet.</Notice>;
  }

  return (
    <>
      <Toolbar>
        <Toolbar.Group label="Source">
          <Form.Select size="sm" aria-label="Source" value={source} onChange={(e) => setSource(e.target.value)}>
            {sources.map((s) => (
              <option key={s.path} value={s.path}>
                {s.path}
              </option>
            ))}
          </Form.Select>
        </Toolbar.Group>
        {state.data && (
          <Toolbar.Group label="Kopia">
            {state.data.inSync ? (
              <StatusBadge kind="ok">in force</StatusBadge>
            ) : (
              <StatusBadge
                kind="error"
                title={`${state.data.missing.length} missing, ${state.data.extra.length} extra`}
              >
                differs from these rules
              </StatusBadge>
            )}
          </Toolbar.Group>
        )}
      </Toolbar>
      <Loaded state={state}>
        {(d) => (
          <DataTable
            label="net rules"
            data={d.rules}
            getRowId={(r) => r.pattern}
            initialSort={{ id: "pattern", desc: false }}
            emptyText="Nothing is excluded for this source."
            columns={[
              PATTERN_COLUMN,
              KIND_COLUMN,
              {
                id: "from",
                header: "From",
                accessor: (r) => r.from,
                cell: (r) => (
                  <StatusBadge kind={r.from === "source" ? "modified" : "info"}>
                    {r.from === "global" ? "Global" : r.from === "source" ? "This source" : "Both"}
                  </StatusBadge>
                ),
              },
              {
                id: "matchesHere",
                header: "Matches here",
                cell: (r) => <PatternVerdict result={byPattern[r.pattern]} />,
              },
              ADDED_COLUMN,
            ]}
          />
        )}
      </Loaded>
    </>
  );
}

export function Ignores() {
  const exState = useLoad(loadExclusions, []);
  const ignState = useLoad(listIgnoredErrors, []);
  const [tab, setTab] = useState("global");
  const [source, setSource] = useState("");
  const [globalAgainst, setGlobalAgainst] = useState("");
  const [message, setMessage] = useState(null);
  const [removing, setRemoving] = useState(null);
  const [editing, setEditing] = useState(null);
  const [fixing, setFixing] = useState(false);
  const [busy, setBusy] = useState(false);

  const done = (kind, text) => {
    setMessage({ kind, text });
    exState.reload();
    ignState.reload();
  };

  const remove = () => {
    setBusy(true);

    const call = removing.mechanism === "exclude" ? removeExclusion(removing.id) : removeIgnoredError(removing.id);

    call
      .then((r) =>
        removing.mechanism === "exclude"
          ? done(
              r.applyError ? "warning" : "success",
              r.applyError
                ? `Removed, but Kopia's policy was not updated: ${r.applyError}`
                : `Removed ${removing.pattern}. The next snapshot includes it again.`,
            )
          : done("success", `Removed ${removing.pattern}. Its errors are reported again.`),
      )
      .catch((e) => done("error", "Not removed: " + errorMessage(e)))
      .finally(() => {
        setBusy(false);
        setRemoving(null);
      });
  };

  const removeAffected = (r) => {
    const call = r.mechanism === "exclude" ? removeExclusion(r.id) : removeIgnoredError(r.id);
    return call.then(() => done("success", `Removed ${r.pattern}.`)).catch((e) => {
      done("error", "Not removed: " + errorMessage(e));
      throw e;
    });
  };

  const fix = () => {
    setBusy(true);
    reconcileExclusions()
      .then((r) =>
        done(
          "success",
          `Kopia's policies now follow the rules (${r.changes.length} ${r.changes.length === 1 ? "policy" : "policies"} changed).`,
        ),
      )
      .catch((e) => done("error", "Not fixed: " + errorMessage(e)))
      .finally(() => {
        setBusy(false);
        setFixing(false);
      });
  };

  const added = (mechanism, pattern, r) => {
    if (mechanism === "exclude") {
      if (r.added.length === 0) {
        done("info", `${pattern} was already a rule.`);
      } else if (r.applyError) {
        done("warning", `Added ${pattern}, but Kopia's policy was not updated: ${r.applyError}`);
      } else {
        done("success", `Added ${pattern}. The next snapshot leaves it out.`);
      }
    } else {
      done("success", `Added ${pattern}. Matching errors stop being reported.`);
    }
  };

  return (
    <Page title="Ignores">
      <Loaded state={exState}>
        {(ex) => (
          <Loaded state={ignState}>
            {(ignRules) => {
              const sources = ex.sources;
              const global = [
                ...ex.rules.filter((r) => !r.source).map((r) => ({ ...r, mechanism: "exclude" })),
                ...ignRules.filter((r) => !r.source).map((r) => ({ ...r, mechanism: "ignore", addedAt: r.created })),
              ];
              const bySource = [
                ...ex.rules.filter((r) => r.source).map((r) => ({ ...r, mechanism: "exclude" })),
                ...ignRules.filter((r) => r.source).map((r) => ({ ...r, mechanism: "ignore", addedAt: r.created })),
              ];
              const current = source || sources.find((s) => s.ownRules > 0)?.path || sources[0]?.path || "";
              const shown = bySource.filter((r) => r.source === current);

              return (
                <>
                  {ex.drift.length > 0 && (
                    <Notice kind="warning" title="Kopia does not follow these rules yet.">
                      <div className="nx-row">
                        <span>{driftHeadline(ex.drift)}</span>
                        <Button size="sm" variant="primary" className="nx-end" onClick={() => setFixing(true)}>
                          Fix
                        </Button>
                      </div>
                      <ExclusionDriftList drift={ex.drift} />
                    </Notice>
                  )}
                  {message && (
                    <Notice kind={message.kind} onClose={() => setMessage(null)}>
                      {message.text}
                    </Notice>
                  )}

                  <TabNav
                    active={tab}
                    onChange={setTab}
                    tabs={[
                      { id: "global", label: "Global rules", badge: global.length },
                      { id: "source", label: "Source rules", badge: bySource.length },
                      { id: "net", label: "Net rules" },
                      { id: "removed", label: "Removed", badge: ex.removed.length || "" },
                    ]}
                  />

                  {tab === "global" && (
                    <>
                      <AddRuleForm
                        source=""
                        sources={sources}
                        onAdded={added}
                        onRemoveAffected={removeAffected}
                        label="Add a global rule"
                      />
                      {sources.length > 0 && (
                        <Toolbar>
                          <Toolbar.Group label="Check against">
                            <Form.Select
                              size="sm"
                              aria-label="Check against"
                              value={globalAgainst || sources[0].path}
                              onChange={(e) => setGlobalAgainst(e.target.value)}
                            >
                              {sources.map((s) => (
                                <option key={s.path} value={s.path}>
                                  check against {s.path}
                                </option>
                              ))}
                            </Form.Select>
                          </Toolbar.Group>
                        </Toolbar>
                      )}
                      <RulesTable
                        rules={global}
                        matchSource={globalAgainst || sources[0]?.path}
                        onEdit={setEditing}
                        onRemove={setRemoving}
                        emptyText="No global rules."
                      />
                    </>
                  )}

                  {tab === "source" && (
                    <>
                      <Toolbar>
                        <Toolbar.Group label="Source">
                          <Form.Select
                            size="sm"
                            aria-label="Source"
                            value={current}
                            onChange={(e) => setSource(e.target.value)}
                          >
                            {sources.map((s) => (
                              <option key={s.path} value={s.path}>
                                {s.path}
                              </option>
                            ))}
                          </Form.Select>
                        </Toolbar.Group>
                      </Toolbar>
                      {current && (
                        <AddRuleForm
                          source={current}
                          sources={sources}
                          onAdded={added}
                          onRemoveAffected={removeAffected}
                          label={`Add a rule for ${current}`}
                        />
                      )}
                      <RulesTable
                        rules={shown}
                        showSource={false}
                        matchSource={current}
                        onEdit={setEditing}
                        onRemove={setRemoving}
                        emptyText="This source has no rules of its own."
                      />
                    </>
                  )}

                  {tab === "net" && (
                    <Panel
                      title="Rules that apply to a source"
                      note="global rules and the source's own, together -- Exclude only: an Ignore errors rule is never written into Kopia's policy, so it has no drift to report here"
                      flush={false}
                    >
                      <NetRules sources={sources} />
                    </Panel>
                  )}

                  {tab === "removed" && (
                    <>
                      <Notice kind="info">
                        Exclude rules only -- removing an Ignore errors rule doesn't keep a record of it.
                      </Notice>
                      <DataTable
                        label="removed rules"
                        data={ex.removed}
                        getRowId={(r) => r.id + r.removedAt}
                        initialSort={{ id: "removed", desc: true }}
                        emptyText="No rule has been removed."
                        columns={[
                          {
                            id: "pattern",
                            header: "Pattern",
                            accessor: (r) => r.pattern,
                            cell: (r) => <PathText>{r.pattern}</PathText>,
                          },
                          {
                            id: "source",
                            header: "Applied to",
                            accessor: (r) => r.source || "",
                            cell: (r) =>
                              r.source ? <PathText>{r.source}</PathText> : <StatusBadge kind="info">Everything</StatusBadge>,
                          },
                          ADDED_COLUMN,
                          {
                            id: "removed",
                            header: "Removed",
                            accessor: (r) => r.removedAt,
                            cell: (r) => <DateTimeText value={r.removedAt} />,
                          },
                        ]}
                      />
                    </>
                  )}

                  <ConfirmDialog
                    show={!!removing}
                    title="Remove this rule?"
                    confirmLabel="Remove"
                    danger
                    busy={busy}
                    onCancel={() => setRemoving(null)}
                    onConfirm={remove}
                  >
                    {removing && (
                      <>
                        <PathText>{removing.pattern}</PathText>{" "}
                        {removing.mechanism === "exclude" ? "stops being left out" : "stops hiding its errors"}
                        {removing.source ? ` of ${removing.source}` : " of every source"}.{" "}
                        {removing.mechanism === "exclude"
                          ? "The next snapshot includes what it matched."
                          : "Matching errors are reported again."}
                      </>
                    )}
                  </ConfirmDialog>

                  {editing && (
                    <EditRuleDialog
                      rule={editing}
                      onClose={() => setEditing(null)}
                      onSaved={(msg) => {
                        setEditing(null);
                        done(msg?.kind || "success", msg?.text || `Saved ${editing.pattern}.`);
                      }}
                      onRemoveAffected={removeAffected}
                    />
                  )}

                  <ConfirmDialog
                    show={fixing}
                    title="Write the rules into Kopia's policies?"
                    confirmLabel="Fix"
                    busy={busy}
                    onCancel={() => setFixing(false)}
                    onConfirm={fix}
                  >
                    <p>These policies change so that Kopia leaves out exactly what the rules say:</p>
                    <ExclusionDriftList drift={ex.drift} />
                    <p>The next snapshot of those sources follows the new lists.</p>
                  </ConfirmDialog>
                </>
              );
            }}
          </Loaded>
        )}
      </Loaded>
    </Page>
  );
}
