import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import { errorMessage } from "../api";
import { useLoad } from "../hooks";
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
  setRespectsUpstream,
} from "../exclusions";
import { addIgnoredError, editIgnoredError, KIND_LABELS, EXPIRY_CHOICES } from "../../utils/ignoredErrors";
import {
  ConfirmDialog,
  ExclusionDriftList,
  Loaded,
  Notice,
  StatusBadge,
  SwitchField,
  DateTimeText,
  PathText,
} from "../ui";

/** How a pattern's scope/depth/folders-only reading explains itself, in words. */
function PatternKind({ pattern }) {
  const d = describePattern(pattern);
  return (
    <span title={`Matches ${d.what}${d.anchored ? " starting at the root of the snapshot source" : " at any depth"}`}>
      {d.scope}
      <span className="nx-muted">, {d.foldersOnly ? "folders only" : "files and folders"}</span>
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

/** One row of a rule list: pattern, type, any shadow warning, move up/down, edit, remove. seq is the full
 * resolved sequence this bucket's rows sit in (upstream rows included) so shadowWarning can see across the
 * bucket boundary into the same bucket's earlier rows and later, more specific buckets. */
function RuleRow({ row, atTop, atBottom, seq, seqIdx, busy, onMove, onEdit, onRemove }) {
  // an Ignore-errors rule is not part of the resolved sequence (it never reaches Kopia's policy), so nothing
  // can shadow it
  const warn = seqIdx < 0 ? null : shadowWarning(seq, seqIdx);
  return (
    <tr>
      <td>
        <PathText>{row.pattern}</PathText>
        {warn && (
          <div className="nx-help" style={{ color: "var(--bs-warning-text-emphasis, #a66a00)" }}>
            ⚠ {warn}
          </div>
        )}
      </td>
      <td>
        <TypePill type={row.type || "exclude"} />
      </td>
      <td style={{ whiteSpace: "nowrap" }}>
        <div className="nx-inline">
          <Button
            size="sm"
            variant="secondary"
            disabled={atTop || busy}
            aria-label={"Move " + row.pattern + " up"}
            onClick={() => onMove(row, -1)}
          >
            ↑
          </Button>
          <Button
            size="sm"
            variant="secondary"
            disabled={atBottom || busy}
            aria-label={"Move " + row.pattern + " down"}
            onClick={() => onMove(row, 1)}
          >
            ↓
          </Button>
        </div>
      </td>
      <td style={{ whiteSpace: "nowrap" }}>
        <div className="nx-inline">
          <Button size="sm" variant="secondary" onClick={() => onEdit(row)}>
            Edit
          </Button>
          <Button size="sm" variant="secondary" onClick={() => onRemove(row)}>
            Remove
          </Button>
        </div>
      </td>
    </tr>
  );
}

/** The shared ordered rule list: used identically for the Global, Source and Target tabs. own is this
 * bucket's own rows of every type, order-sorted -- what this table renders and what Move's up/down bounds
 * apply to, the same list the server moves a rule within. seq is the full resolved Exclude/Include sequence
 * for this bucket's context, for shadow warnings. */
function RuleList({ own, seq, busyId, onMove, onEdit, onRemove, emptyText }) {
  if (own.length === 0) {
    return <div className="nx-help">{emptyText}</div>;
  }
  return (
    <div className="nx-table-scroll">
      <table className="table table-sm">
        <tbody>
          {own.map((row, idx) => (
            <RuleRow
              key={row.id}
              row={row}
              atTop={idx === 0}
              atBottom={idx === own.length - 1}
              seq={seq}
              seqIdx={seq.findIndex((s) => s.id === row.id)}
              busy={busyId === row.id}
              onMove={onMove}
              onEdit={onEdit}
              onRemove={onRemove}
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** The Add-rule form shared by the Global/Source/Target tabs. allowIgnore is false for Target (Ignore
 * errors has no Target tier -- see the server's own Add, which rejects the combination). */
function AddRuleForm({ level, source, repoId, allowIgnore, onAdded }) {
  const [type, setType] = useState("exclude");
  const [pattern, setPattern] = useState("");
  const [kind, setKind] = useState("");
  const [days, setDays] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const trimmed = pattern.trim();
  // A line break or comma separates several patterns in one go (e.g. pasting "*.jpg, *.zip"); a comma can
  // still appear inside a single real pattern (there's no quoting for it), so this is a convenience split,
  // not an escape mechanism -- a pattern that genuinely needs a literal comma has to be added on its own.
  const patterns = trimmed
    .split(/[\n,]+/)
    .map((p) => p.trim())
    .filter((p) => p !== "");

  const add = (e) => {
    e.preventDefault();
    if (patterns.length === 0) {
      return;
    }
    setBusy(true);
    setError("");

    // Sequential, not Promise.all: each add assigns the next Order in the bucket server-side, so
    // concurrent requests could race for the same slot.
    patterns
      .reduce(
        (chain, p) =>
          chain.then(() =>
            type === "ignore"
              ? addIgnoredError({ source, pattern: p, kind, expiresDays: days })
              : addRule({ level, source, pattern: p, type }, repoId),
          ),
        Promise.resolve(),
      )
      .then(() => {
        setPattern("");
        onAdded(type, patterns.join(", "));
      })
      .catch((err) => setError(errorMessage(err)))
      .finally(() => setBusy(false));
  };

  return (
    <Form onSubmit={add} className="nx-row">
      <Form.Select
        size="sm"
        style={{ width: "auto" }}
        aria-label="Type"
        value={type}
        onChange={(e) => setType(e.target.value)}
      >
        <option value="exclude">Exclude</option>
        <option value="include">Include</option>
        {allowIgnore && <option value="ignore">Ignore errors</option>}
      </Form.Select>
      <Form.Control
        size="sm"
        className="nx-search"
        placeholder="node_modules/, Projects/**/build/, *.tmp  (comma-separate to add more than one)"
        aria-label="Pattern"
        value={pattern}
        onChange={(e) => setPattern(e.target.value)}
      />
      {type === "ignore" && (
        <>
          <Form.Select
            size="sm"
            style={{ width: "auto" }}
            aria-label="Error kind"
            value={kind}
            onChange={(e) => setKind(e.target.value)}
          >
            <option value="">any kind</option>
            {Object.keys(KIND_LABELS).map((k) => (
              <option key={k} value={k}>
                {KIND_LABELS[k]}
              </option>
            ))}
          </Form.Select>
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
      {error && <Notice kind="error">{error}</Notice>}
    </Form>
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
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const trimmed = pattern.trim();

  const save = () => {
    if (!trimmed) {
      return;
    }
    setBusy(true);
    setError("");

    const action = isIgnore
      ? editIgnoredError(rule.id, { pattern: trimmed, kind, expiresDays: days })
      : editRule(rule.id, { pattern: trimmed, type }, rule.repoId);

    action
      .then(() => onSaved())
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
      disabled={!trimmed}
      onCancel={onClose}
      onConfirm={save}
    >
      {!isIgnore && (
        <Form.Group className="nx-row">
          <Form.Check
            inline
            type="radio"
            name="edit-type"
            id="edit-type-excl"
            label="Exclude"
            checked={type === "exclude"}
            onChange={() => setType("exclude")}
          />
          <Form.Check
            inline
            type="radio"
            name="edit-type"
            id="edit-type-incl"
            label="Include"
            checked={type === "include"}
            onChange={() => setType("include")}
          />
        </Form.Group>
      )}
      <Form.Group>
        <Form.Label>Pattern</Form.Label>
        <Form.Control size="sm" aria-label="Pattern" value={pattern} onChange={(e) => setPattern(e.target.value)} />
      </Form.Group>
      {trimmed && (
        <div className="nx-help">
          <PatternKind pattern={trimmed} />
        </div>
      )}
      {isIgnore && (
        <Form.Group className="nx-row">
          <Form.Label>Error kind</Form.Label>
          <Form.Select
            size="sm"
            style={{ width: "auto" }}
            aria-label="Error kind"
            value={kind}
            onChange={(e) => setKind(e.target.value)}
          >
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
      {error && <Notice kind="error">{error}</Notice>}
    </ConfirmDialog>
  );
}

/** One bucket's rules: a respect-upstream toggle (only a source or a source/target has an upstream), the
 * rule list, and the add-row form. Loads its own respect-upstream state since it only matters for this one
 * (source, repoId) context. */
function RulesTab({ level, source, repoId, upstreamLabel, rules, onChanged, onEdit, onRemove, template = false }) {
  // The bucket this tab edits, and -- for Target -- its own upstream (Source) too, since the sequence
  // Target resolves into depends on whether Source itself respects Global, one level further up.
  const hasUpstream = level === "source" || level === "target";
  const ownResp = useLoad(() => loadRespectsUpstream(source, repoId), [source, repoId], { enabled: hasUpstream });
  const sourceResp = useLoad(() => loadRespectsUpstream(source, ""), [source], { enabled: level === "target" });
  const [savingRespect, setSavingRespect] = useState(false);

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

  const move = (row, dir) => {
    moveRule(row.id, dir < 0 ? "up" : "down")
      .then(() => onChanged("success", null))
      .catch((e) => onChanged("error", "Not moved: " + errorMessage(e)));
  };
  const remove = (row) => onRemove(row);

  const toggleRespect = (checked) => {
    setSavingRespect(true);
    setRespectsUpstream(source, repoId, checked)
      .then(() => {
        ownResp.reload();
        onChanged("success", null);
      })
      .catch((e) => onChanged("error", "Not saved: " + errorMessage(e)))
      .finally(() => setSavingRespect(false));
  };

  return (
    <>
      {hasUpstream && (
        <SwitchField
          label={"Respect " + upstreamLabel + "'s rules"}
          checked={ownResp.data}
          disabled={savingRespect}
          onChange={toggleRespect}
        />
      )}
      {level === "target" && own.length === 0 && ownResp.data && (
        <Notice kind="info">No target-specific rules yet -- this target follows {source}'s own Source rules.</Notice>
      )}
      <RuleList
        own={own}
        seq={seq}
        onMove={move}
        onEdit={onEdit}
        onRemove={remove}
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
      <AddRuleForm
        level={level}
        source={source}
        repoId={repoId}
        allowIgnore={level === "global" || level === "source"}
        onAdded={(type, pattern) => onChanged("success", `Added ${pattern}.`)}
      />
    </>
  );
}

/** A bucket's removed rules, folded away: each propagate puts its template's old rules here too. */
function RemovedRules({ removed, onRestored, onError }) {
  if (removed.length === 0) {
    return null;
  }
  return (
    <details data-testid="removed-rules">
      <summary>Removed rules ({removed.length})</summary>
      <div className="nx-table-scroll">
        <table className="table table-sm">
          <tbody>
            {removed.map((r) => (
              <tr key={r.id + r.removedAt}>
                <td className="nx-muted" style={{ textDecoration: "line-through" }}>
                  <PathText>{r.pattern}</PathText>
                </td>
                <td>
                  <TypePill type={r.type || "exclude"} />
                </td>
                <td className="nx-muted" style={{ whiteSpace: "nowrap" }}>
                  <DateTimeText value={r.removedAt} ago />
                </td>
                <td style={{ whiteSpace: "nowrap" }}>
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() =>
                      restoreRemovedRule(r.id)
                        .then(() => onRestored(r.pattern))
                        .catch((e) => onError("Not restored: " + errorMessage(e)))
                    }
                  >
                    Restore
                  </Button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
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
      <div className="nx-help" style={{ textTransform: "uppercase", letterSpacing: "0.04em", fontSize: "0.72rem" }}>
        {title}
      </div>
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
export function RulesPanel({
  source = "",
  repoId = "",
  upstreamLabel = "Source",
  level = "target",
  template = false,
  onChanged,
}) {
  const exState = useLoad(loadExclusions, [source, repoId]);
  const [message, setMessage] = useState(null);
  const [removing, setRemoving] = useState(null);
  const [editing, setEditing] = useState(null);
  const [busy, setBusy] = useState(false);

  const done = (kind, text) => {
    if (text) {
      setMessage({ kind, text });
    }
    exState.reload();
    onChanged?.();
  };

  const remove = () => {
    setBusy(true);
    removeRule(removing.id)
      .then(() => done("success", `Removed ${removing.pattern}.`))
      .catch((e) => done("error", "Not removed: " + errorMessage(e)))
      .finally(() => {
        setBusy(false);
        setRemoving(null);
      });
  };

  return (
    <Loaded state={exState}>
      {(ex) => (
        <>
          {message && (
            <Notice kind={message.kind} onClose={() => setMessage(null)}>
              {message.text}
            </Notice>
          )}
          <RulesTab
            level={level}
            template={template}
            source={source}
            repoId={repoId}
            upstreamLabel={upstreamLabel}
            rules={ex.rules}
            onChanged={done}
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
            onRestored={(pattern) => done("success", `Restored ${pattern}.`)}
            onError={(text) => done("error", text)}
          />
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
                {template ? "is removed from this template" : "stops applying to " + source}. You can restore it later
                under Removed rules below.
              </>
            )}
          </ConfirmDialog>
          {editing && (
            <EditRuleDialog
              rule={editing}
              onClose={() => setEditing(null)}
              onSaved={() => {
                setEditing(null);
                done("success", `Saved ${editing.pattern}.`);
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
        upstreamLabel="Global"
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
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState(null);
  const drift = state.data?.drift ?? [];

  const fix = () => {
    setBusy(true);
    reconcileExclusions()
      .then((r) =>
        setMessage({ kind: "success", text: `Kopia's policies now follow the rules (${r.changes.length} changed).` }),
      )
      .catch((e) => setMessage({ kind: "error", text: "Not fixed: " + errorMessage(e) }))
      .finally(() => {
        setBusy(false);
        setConfirming(false);
        state.reload();
      });
  };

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
      {message && (
        <Notice kind={message.kind} onClose={() => setMessage(null)}>
          {message.text}
        </Notice>
      )}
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
