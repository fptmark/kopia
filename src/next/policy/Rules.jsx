import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { useAction, useLoad, useNotice } from "../hooks";
import {
  describePattern,
  loadExclusions,
  loadRespectsUpstream,
  reconcileExclusions,
  resolveEffectiveSequence,
  shadowWarning,
  addRule,
  editRule,
  removeRule,
  moveRule,
  restoreRemovedRule,
} from "../exclusions";
import { addIgnoredError, editIgnoredError } from "../../utils/ignoredErrors";
import { bucketTemplate } from "../templates";
import { useRepoNames } from "../repos";
import { RuleOrigin, TemplateChip } from "./TemplateChips";
import {
  Check,
  ConfirmDialog,
  DataTable,
  DateTimeText,
  ErrorKindSelect,
  ExclusionDriftList,
  Field,
  FieldRow,
  FormBox,
  IgnoreFields,
  IgnoreForSelect,
  Loaded,
  Muted,
  Notice,
  NoticeBar,
  PathText,
  Select,
  StatusBadge,
  TextInput,
} from "../ui";

/** How a pattern's scope/depth/folders-only reading explains itself, in words. */
function PatternKind({ pattern }) {
  const d = describePattern(pattern);
  return (
    <span title={`Matches ${d.what}${d.anchored ? " starting at the root of the snapshot source" : " at any depth"}`}>
      {d.scope}
      <Muted>, {d.foldersOnly ? "folders only" : "files and folders"}</Muted>
    </span>
  );
}

const TYPE_LABEL = { exclude: "Exclude", include: "Include", ignore: "Ignore errors" };
const TYPE_BADGE_KIND = { exclude: "neutral", include: "ok", ignore: "info" };

function TypePill({ type }) {
  return <StatusBadge kind={TYPE_BADGE_KIND[type] || "neutral"}>{TYPE_LABEL[type] || type}</StatusBadge>;
}

function driftHeadline(drift) {
  if (drift.length === 1) {
    const target = drift[0].target;
    return target === "global"
      ? "The global policy doesn't match the rules."
      : `${target}'s backup policy doesn't match its rules.`;
  }
  return `${drift.length} policies don't match their rules.`;
}

/** The shared ordered rule list: used identically for the Global, Source and Target tabs. own is this
 * bucket's own rows of every type, order-sorted (weakest first) -- what this table renders, strongest first,
 * and what Move's up/down bounds apply to, the same list the server moves a rule within. Up raises a rule's
 * priority, which is a later place in that order. seq is the full resolved Exclude/Include sequence
 * for this bucket's context, so a rule shadowed across the bucket boundary (by an earlier row of the same
 * bucket, or a later, more specific one) is flagged. */
function RuleList({ own, seq, busy, onMove, onEdit, selection, emptyText, repos, showOrigin = false }) {
  // the last matching rule wins, so the list is stored weakest first; it is shown strongest first
  const shown = [...own].reverse();
  const columns = [
    {
      id: "pattern",
      cell: (row) => {
        // an Ignore-errors rule is not part of the resolved sequence (it never reaches Kopia's policy), so
        // nothing can shadow it
        const at = seq.findIndex((r) => r.id === row.id);
        const warn = at < 0 ? null : shadowWarning(seq, at);
        return (
          <>
            <PathText>{row.pattern}</PathText>
            {warn && <div className="nx-help nx-warn-text">⚠ {warn}</div>}
          </>
        );
      },
    },
    { id: "type", cell: (row) => <TypePill type={row.type || "exclude"} /> },
    ...(showOrigin ? [{ id: "from", cell: (row) => <RuleOrigin rule={row} repos={repos} /> }] : []),
    {
      id: "move",
      cell: (row) => {
        const at = shown.findIndex((r) => r.id === row.id);
        return (
          <div className="nx-inline">
            <Button
              size="sm"
              variant="secondary"
              disabled={at === 0 || busy}
              aria-label={"Move " + row.pattern + " up"}
              onClick={() => onMove(row, -1)}
            >
              ↑
            </Button>
            <Button
              size="sm"
              variant="secondary"
              disabled={at === shown.length - 1 || busy}
              aria-label={"Move " + row.pattern + " down"}
              onClick={() => onMove(row, 1)}
            >
              ↓
            </Button>
          </div>
        );
      },
    },
    {
      id: "actions",
      cell: (row) => (
        <div className="nx-inline">
          <Button size="sm" variant="secondary" onClick={() => onEdit(row)}>
            Edit
          </Button>
        </div>
      ),
    },
  ];
  return (
    <DataTable
      label="rules"
      data={shown}
      columns={columns}
      getRowId={(r) => r.id}
      selection={selection}
      head={false}
      paged={false}
      compact
      emptyText={emptyText}
    />
  );
}

/** The Add-rule form shared by the Global/Source/Target tabs. allowIgnore is false for Target (Ignore
 * errors has no Target tier -- see the server's own Add, which rejects the combination). */
/** The patterns typed into the add-rule box: split at spaces, commas, semicolons and line breaks, except inside
 * double quotes. */
export function splitPatterns(text) {
  return [...text.matchAll(/"([^"]*)"|[^\s,;"]+/g)].map((m) => (m[1] ?? m[0]).trim()).filter((p) => p !== "");
}

function AddRuleForm({ level, source, repoId, allowIgnore, notice, onChanged }) {
  const [type, setType] = useState("exclude");
  const [pattern, setPattern] = useState("");
  const [kind, setKind] = useState("");
  const [days, setDays] = useState(0);
  const { busy, run } = useAction(notice);

  // A space, comma, semicolon or line break separates several patterns in one go (e.g. pasting "*.jpg, *.zip").
  // A pattern that itself holds a space (a folder like "Application Support") goes in double quotes.
  const patterns = splitPatterns(pattern);

  const add = (e) => {
    e.preventDefault();
    if (patterns.length === 0) {
      return;
    }

    // Sequential, not Promise.all: each add assigns the next Order in the bucket server-side, so
    // concurrent requests could race for the same slot.
    run(
      () =>
        patterns.reduce(
          (chain, p) =>
            chain.then(() =>
              type === "ignore"
                ? addIgnoredError({ source, pattern: p, kind, expiresDays: days })
                : addRule({ level, source, pattern: p, type }, repoId),
            ),
          Promise.resolve(),
        ),
      {
        ok: `Added ${patterns.join(", ")}.`,
        fail: "Not added",
        then: () => {
          setPattern("");
          onChanged();
        },
      },
    );
  };

  return (
    <FormBox onSubmit={add} className="nx-row nx-add-rule">
      <Select size="sm" className="nx-w-auto" aria-label="Type" value={type} onChange={(v) => setType(v)}>
        <option value="exclude">Exclude</option>
        <option value="include">Include</option>
        {allowIgnore && <option value="ignore">Ignore errors</option>}
      </Select>
      <TextInput
        size="sm"
        className="nx-rule-pattern"
        placeholder="node_modules/ *.tmp  (space, comma or ; between several)"
        aria-label="Pattern"
        value={pattern}
        onChange={(v) => setPattern(v)}
      />
      {type === "ignore" && (
        <>
          <ErrorKindSelect kind={kind} onChange={setKind} />
          <IgnoreForSelect days={days} onChange={setDays} />
        </>
      )}
      <Button size="sm" variant="primary" type="submit" disabled={patterns.length === 0 || busy}>
        {patterns.length > 1 ? `Add ${patterns.length} rules` : "Add rule"}
      </Button>
      {patterns.length === 1 && (
        <span className="nx-help">
          <PatternKind pattern={patterns[0]} />
        </span>
      )}
    </FormBox>
  );
}

/** Edits a rule's pattern, and for Exclude/Include, lets it switch to the other of the two; for Ignore
 * errors, its kind and expiry. The mechanism itself (Exclude/Include vs. Ignore errors) is fixed here --
 * re-homing a rule to the other mechanism is still a remove-then-add, same as moving it to a different
 * level or target already is. */
function EditRuleDialog({ rule, onClose, onSaved }) {
  const isIgnore = (rule.type || "exclude") === "ignore";
  const [type, setType] = useState(rule.type || "exclude");
  const [pattern, setPattern] = useState(rule.pattern);
  const [kind, setKind] = useState(rule.kind || "");
  const [days, setDays] = useState(rule.expires ? 30 : 0);
  // its own notice: a failure shows in the dialog, which stays open
  const notice = useNotice();
  const { busy, run } = useAction(notice);

  const trimmed = pattern.trim();

  const save = () => {
    if (!trimmed) {
      return;
    }
    run(
      () =>
        isIgnore
          ? editIgnoredError(rule.id, { pattern: trimmed, kind, expiresDays: days })
          : editRule(rule.id, { pattern: trimmed, type }, rule.repoId),
      { fail: "Not saved", then: onSaved },
    );
  };

  return (
    <ConfirmDialog
      show
      title="Edit rule"
      confirmLabel="Save"
      busy={busy}
      disabled={!trimmed}
      onCancel={onClose}
      onConfirm={save}
    >
      {!isIgnore && (
        <FieldRow>
          <Check
            inline
            type="radio"
            name="edit-type"
            id="edit-type-excl"
            label="Exclude"
            checked={type === "exclude"}
            onChange={() => setType("exclude")}
          />
          <Check
            inline
            type="radio"
            name="edit-type"
            id="edit-type-incl"
            label="Include"
            checked={type === "include"}
            onChange={() => setType("include")}
          />
        </FieldRow>
      )}
      <Field label="Pattern">
        <TextInput size="sm" aria-label="Pattern" value={pattern} onChange={(v) => setPattern(v)} />
      </Field>
      {trimmed && (
        <div className="nx-help">
          <PatternKind pattern={trimmed} />
        </div>
      )}
      {isIgnore && <IgnoreFields kind={kind} onKind={setKind} days={days} onDays={setDays} />}
      <NoticeBar notice={notice} />
    </ConfirmDialog>
  );
}

/** The rules a source on a target follows live from the levels above it (it does not hold its own copy), each
 * with the template it sits in. Read only: change them in that template. */
function InheritedRules({ seq, source, repoId, repos }) {
  const rows = seq.filter((r) => !(r.source === source && (r.repoId || "") === repoId));
  if (rows.length === 0) {
    return null;
  }
  const columns = [
    {
      id: "pattern",
      cell: (r) => <PathText>{r.pattern}</PathText>,
    },
    { id: "type", cell: (r) => <TypePill type={r.type || "exclude"} /> },
    {
      id: "from",
      cell: (r) => (
        <>
          <TemplateChip template={bucketTemplate(r)} repos={repos} /> <Muted>followed live</Muted>
        </>
      ),
    },
  ];
  return (
    <div data-testid="inherited-rules">
      <h2 className="fs-6">Followed from templates</h2>
      <DataTable
        label="inherited rules"
        data={rows}
        columns={columns}
        getRowId={(r) => r.id}
        head={false}
        paged={false}
        compact
      />
    </div>
  );
}

/** One bucket's rules: a respect-upstream toggle (only a source or a source/target has an upstream), the
 * rule list, and the add-row form. Loads its own respect-upstream state since it only matters for this one
 * (source, repoId) context. */
function RulesTab({ level, source, repoId, rules, notice, onChanged, onEdit, onRemove, template = false, repos }) {
  const [selected, setSelected] = useState({});
  // The bucket this tab edits, and -- for Target -- its own upstream (Source) too, since the sequence
  // Target resolves into depends on whether Source itself respects Global, one level further up.
  const hasUpstream = level === "source" || level === "target";
  const ownResp = useLoad(() => loadRespectsUpstream(source, repoId), [source, repoId], { enabled: hasUpstream });
  const sourceResp = useLoad(() => loadRespectsUpstream(source, ""), [source], { enabled: level === "target" });
  const { run } = useAction(notice);

  const loaded = !hasUpstream || (ownResp.data !== undefined && (level !== "target" || sourceResp.data !== undefined));
  if (!loaded) {
    return null;
  }

  // not taken from seq: that leaves out Ignore-errors rules, which still have to be listed here
  const own = rules.filter((r) => r.source === source && (r.repoId || "") === repoId).sort((a, b) => a.order - b.order);
  // a template stands alone, so only its own rules can shadow each other
  const seq = template
    ? own.filter((r) => r.type !== "ignore")
    : resolveEffectiveSequence(rules, source, repoId, {
        sourceRespects: level === "target" ? sourceResp.data : ownResp.data,
        targetRespects: level === "target" ? ownResp.data : true,
      });

  const move = (row, dir) =>
    // the list shows the strongest rule first, the server keeps it weakest first: up here is later there
    run(() => moveRule(row.id, dir < 0 ? "down" : "up"), { fail: "Not moved", then: onChanged });
  const chosen = own.filter((r) => selected[r.id]);

  return (
    <>
      <AddRuleForm
        level={level}
        source={source}
        repoId={repoId}
        allowIgnore={level === "global" || level === "source"}
        notice={notice}
        onChanged={onChanged}
      />
      {level === "target" && own.length === 0 && ownResp.data && (
        <Notice kind="info">No target-specific rules yet -- this target follows {source}'s own Source rules.</Notice>
      )}
      <div className="nx-bulk-bar">
        <Button
          size="sm"
          variant="secondary"
          disabled={chosen.length === 0}
          onClick={() => onRemove(chosen)}
          data-testid="remove-selected"
        >
          {chosen.length > 0 ? `Remove ${chosen.length} selected` : "Remove selected"}
        </Button>
      </div>
      <RuleList
        own={own}
        seq={seq}
        repos={repos}
        showOrigin={!template && level === "target"}
        onMove={move}
        onEdit={onEdit}
        selection={{ selected, onChange: setSelected }}
        emptyText={
          template
            ? "No rules in this template."
            : level === "global"
              ? "No global rules."
              : level === "source"
                ? "This source has no rules of its own."
                : "No rules for this target yet."
        }
      />
      {!template && level === "target" && <InheritedRules seq={seq} source={source} repoId={repoId} repos={repos} />}
    </>
  );
}

/** A bucket's removed rules, folded away: each propagate puts its template's old rules here too. */
function RemovedRules({ removed, notice, onChanged }) {
  const { run } = useAction(notice);
  if (removed.length === 0) {
    return null;
  }
  const columns = [
    {
      id: "pattern",
      cell: (r) => (
        <span className="nx-muted nx-struck">
          <PathText>{r.pattern}</PathText>
        </span>
      ),
    },
    { id: "type", cell: (r) => <TypePill type={r.type || "exclude"} /> },
    {
      id: "removed",
      cell: (r) => (
        <span className="nx-muted">
          <DateTimeText value={r.removedAt} ago />
        </span>
      ),
    },
    {
      id: "restore",
      cell: (r) => (
        <Button
          size="sm"
          variant="secondary"
          onClick={() =>
            run(() => restoreRemovedRule(r.id), {
              ok: `Restored ${r.pattern}.`,
              fail: "Not restored",
              then: onChanged,
            })
          }
        >
          Restore
        </Button>
      ),
    },
  ];
  return (
    <details data-testid="removed-rules">
      <summary>Removed rules ({removed.length})</summary>
      <DataTable
        label="removed rules"
        data={removed}
        columns={columns}
        getRowId={(r) => r.id + r.removedAt}
        head={false}
        paged={false}
        compact
      />
    </details>
  );
}

/** What a source on one target ends up with once every level it follows is applied. */
function EffectiveRules({ source, repoId, rules }) {
  const sourceResp = useLoad(() => loadRespectsUpstream(source, ""), [source]);
  const targetResp = useLoad(() => loadRespectsUpstream(source, repoId), [source, repoId]);

  if (sourceResp.data === undefined || targetResp.data === undefined) {
    return null;
  }

  const seq = resolveEffectiveSequence(rules, source, repoId, {
    sourceRespects: sourceResp.data,
    targetRespects: targetResp.data,
  });
  const ignoreSeq = rules
    .filter((r) => r.type === "ignore" && (r.source === "" || r.source === source))
    .filter((r) => r.source === "" || sourceResp.data)
    .sort((a, b) => a.order - b.order);

  const excluded = [];
  const included = [];
  seq.forEach((r, i) => {
    if (shadowWarning(seq, i)) {
      return;
    }
    (r.type === "include" ? included : excluded).push(r.pattern);
  });
  const ignored = [...new Set(ignoreSeq.map((r) => r.pattern))];

  const group = (title, arr, emptyText) => (
    <div className="col-sm-4">
      <div className="nx-help nx-eyebrow">{title}</div>
      {arr.length === 0 ? (
        <div className="nx-help">{emptyText}</div>
      ) : (
        <ul className="list-unstyled">
          {arr.map((p) => (
            <li key={p} className="nx-path nx-rule-item">
              {p}
            </li>
          ))}
        </ul>
      )}
    </div>
  );

  return (
    <div className="row" data-testid="effective-rules">
      {group("Excluded", [...new Set(excluded)], "Nothing excluded.")}
      {group("Included anyway", [...new Set(included)], "No exceptions.")}
      {group("Errors hidden", ignored, "None.")}
    </div>
  );
}

/**
 * The Rules tab of a policy or a template: its bucket's rules, what has been removed from it, and -- for a
 * source on a target (template false, level "target") -- what is in effect there. level "repo" is a target
 * template: every source on one target.
 */
export function RulesPanel({ source = "", repoId = "", level = "target", template = false, onChanged }) {
  const exState = useLoad(loadExclusions, [source, repoId]);
  const { repos } = useRepoNames();
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const [removing, setRemoving] = useState(null);
  const [editing, setEditing] = useState(null);

  // whatever changed a rule: read the rules again, and tell the editor around us
  const changed = () => {
    exState.reload();
    onChanged?.();
  };

  const remove = () =>
    run(() => removing.reduce((chain, r) => chain.then(() => removeRule(r.id)), Promise.resolve()), {
      ok: removing.length === 1 ? `Removed ${removing[0].pattern}.` : `Removed ${removing.length} rules.`,
      fail: "Not removed",
      then: changed,
    }).then(() => setRemoving(null));

  return (
    <Loaded state={exState}>
      {(ex) => (
        <>
          <NoticeBar notice={notice} />
          <RulesTab
            level={level}
            template={template}
            source={source}
            repoId={repoId}
            rules={ex.rules}
            repos={repos}
            notice={notice}
            onChanged={changed}
            onEdit={setEditing}
            onRemove={setRemoving}
          />
          {!template && (
            <>
              <h2 className="fs-6">In effect</h2>
              {/* keyed by the rules so that flipping a respect switch above is read again here */}
              <EffectiveRules key={JSON.stringify(ex.rules)} source={source} repoId={repoId} rules={ex.rules} />
            </>
          )}
          <RemovedRules
            removed={(ex.removed ?? []).filter((r) => r.source === source && (r.repoId || "") === repoId)}
            notice={notice}
            onChanged={changed}
          />
          <ConfirmDialog
            show={!!removing}
            title={removing?.length > 1 ? `Remove ${removing.length} rules?` : "Remove this rule?"}
            confirmLabel="Remove"
            danger
            busy={busy}
            onCancel={() => setRemoving(null)}
            onConfirm={remove}
          >
            {removing && (
              <>
                {removing.map((r, i) => (
                  <span key={r.id}>
                    {i > 0 && ", "}
                    <PathText>{r.pattern}</PathText>
                  </span>
                ))}{" "}
                {removing.length > 1 ? "are" : "is"} removed {template ? "from this template" : "from " + source}. You
                can restore {removing.length > 1 ? "them" : "it"} later under Removed rules below.
              </>
            )}
          </ConfirmDialog>
          {editing && (
            <EditRuleDialog
              rule={editing}
              onClose={() => setEditing(null)}
              onSaved={() => {
                setEditing(null);
                notice.success(`Saved ${editing.pattern}.`);
                changed();
              }}
            />
          )}
        </>
      )}
    </Loaded>
  );
}

const TEMPLATE_RULES_HELP = {
  global:
    "Sources set up from templates get these Exclude and Include rules when you propagate; other sources follow them right away. Ignore errors rules always apply right away.",
  source:
    "Targets set up from templates get these Exclude and Include rules when you propagate; others follow them right away. Ignore errors rules always apply right away.",
  target: "These reach a source on this target only when it is generated or you propagate.",
};

/** A policy template's own rules. */
export function TemplateRulesPanel({ level, source, repoId, onChanged }) {
  return (
    <>
      <div className="nx-help">Rules are saved as you make them. {TEMPLATE_RULES_HELP[level]}</div>
      <RulesPanel
        level={level === "target" ? "repo" : level}
        source={source}
        repoId={repoId}
        template
        onChanged={onChanged}
      />
    </>
  );
}

/** Says when Kopia's stored policies no longer match the rules, and writes them again on request. */
export function DriftNotice() {
  const state = useLoad(loadExclusions, []);
  const [confirming, setConfirming] = useState(false);
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const drift = state.data?.drift ?? [];

  const fix = () =>
    run(reconcileExclusions, {
      ok: (r) => `Kopia's policies now follow the rules (${r.changes.length} changed).`,
      fail: "Not fixed",
    }).then(() => {
      setConfirming(false);
      state.reload();
    });

  return (
    <>
      {drift.length > 0 && (
        <Notice kind="warning" title="Kopia does not follow these rules yet.">
          <div className="nx-row">
            <span>{driftHeadline(drift)}</span>
            <Button size="sm" variant="primary" className="nx-end" onClick={() => setConfirming(true)}>
              Fix
            </Button>
          </div>
          <ExclusionDriftList drift={drift} />
        </Notice>
      )}
      <NoticeBar notice={notice} />
      <ConfirmDialog
        show={confirming}
        title="Write the rules into Kopia's policies?"
        confirmLabel="Fix"
        busy={busy}
        onCancel={() => setConfirming(false)}
        onConfirm={fix}
      >
        <p>These policies change so that Kopia leaves out exactly what the rules say:</p>
        <ExclusionDriftList drift={drift} />
        <p>The next snapshot of those sources follows the new lists.</p>
      </ConfirmDialog>
    </>
  );
}
