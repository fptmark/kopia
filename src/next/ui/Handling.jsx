import React, { useState } from "react";
import Form from "react-bootstrap/Form";
import { errorMessage } from "../api";
import { addExclusions, escapeLiteral, removeExclusion } from "../exclusions";
import { addIgnoredError, EXPIRY_CHOICES, KIND_LABELS, removeIgnoredError } from "../../utils/ignoredErrors";
import { PathText, StatusBadge } from "./Cells";
import { ConfirmDialog } from "./ConfirmDialog";
import { Notice } from "./Feedback";

/** path relative to source, no leading or trailing slash. */
function relativePath(source, path) {
  const s = source.endsWith("/") ? source.slice(0, -1) : source;
  const rel = path === s ? "" : path.startsWith(s + "/") ? path.slice(s.length + 1) : path;
  return rel.replace(/\/+$/, "");
}

/** The anchored, house-syntax pattern naming exactly this one object (same construction
 * FailedFiles.jsx's dialogs use, so a rule made here reads the same way), with the object's own name
 * escaped so a real one with gitignore-special characters (a macOS Mail "[Gmail].mbox" folder) always
 * matches literally. */
function exactPattern(source, path, isDir) {
  const rel = relativePath(source, path);
  return "/" + escapeLiteral(rel) + (isDir ? "/" : "");
}

/** Which side, if either, is currently in effect for display: Excluded wins (the object is never read, so
 * an Ignore rule on the same object is inert) -- see the handling-control design discussion. */
function currentChoice(status) {
  if (status?.excluded) {
    return "excl";
  }
  if (status?.ignored) {
    return "ign";
  }
  return "none";
}

/** Shows an object's current Exclude/Ignore status, and opens the control to change it. status is a row
 * from loadRulesStatus (gui/src/next/rules.js), or undefined while it's still loading. */
export function HandlingBadge({ source, path, isDir, status, onChange }) {
  const [open, setOpen] = useState(false);

  if (!status) {
    return null;
  }

  const label = status.excluded ? "Excluded" : status.ignored ? "Errors ignored" : "Handling";
  const kind = status.excluded ? "warning" : status.ignored ? "info" : "neutral";

  return (
    <>
      <button
        type="button"
        className="btn btn-sm nx-icon-btn"
        data-testid="handling-badge"
        onClick={() => setOpen(true)}
      >
        <StatusBadge kind={kind}>{label}</StatusBadge>
      </button>
      {open && (
        <HandlingDialog
          source={source}
          path={path}
          isDir={isDir}
          status={status}
          onClose={() => setOpen(false)}
          onDone={() => {
            setOpen(false);
            onChange?.();
          }}
        />
      )}
    </>
  );
}

/**
 * None / Exclude / Ignore errors for one object, with the pre-flight check: switching away from a side
 * whose coverage is an exact rule for this object is a clean remove-then-add; switching away from a side
 * covered only by a broader rule is blocked, since there is no single rule here to clear -- edit it on the
 * Exclusions or Ignored-errors page instead. Adding a new side over a broader rule on the other side is
 * allowed (layering is harmless -- whichever mechanism actually omits the object makes the other inert for
 * it), with a plain note when it would currently be inert.
 */
export function HandlingDialog({ source, path, isDir, status, onClose, onDone }) {
  const [choice, setChoice] = useState(currentChoice(status));
  const [pattern, setPattern] = useState(exactPattern(source, path, isDir));
  const [kind, setKind] = useState("");
  const [days, setDays] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const trimmed = pattern.trim();
  const broadExcluded = status.excluded && !status.excludeExact;
  const broadIgnored = status.ignored && !status.ignoreExact;

  // "None" needs both sides off; a side covered only by a broader rule can't be cleared from here. Picking
  // Exclude or Ignore is never blocked -- the other side, if broad, just stays (harmless layering, see the
  // note below) since whichever mechanism actually omits the object makes the other inert for it.
  const blocked = choice === "none" && (broadExcluded || broadIgnored);
  const unchanged = choice === "none" && currentChoice(status) === "none";
  const needsPattern = (choice === "excl" || choice === "ign") && !trimmed;

  const note =
    choice === "excl" && broadIgnored
      ? "Still covered by a broader ignore rule -- it just won't matter once this is excluded."
      : choice === "ign" && broadExcluded
        ? `Still excluded by the broader rule ${status.excludePattern} -- this ignore rule won't do anything until that changes.`
        : "";

  const cleanupOldExact = () => {
    const removals = [];
    if (choice !== "excl" && status.excludeExact) {
      for (const id of status.excludeRuleIds || []) {
        removals.push(removeExclusion(id));
      }
    }
    if (choice !== "ign" && status.ignoreExact) {
      for (const id of status.ignoreRuleIds || []) {
        removals.push(removeIgnoredError(id));
      }
    }
    return Promise.all(removals);
  };

  const save = () => {
    setBusy(true);
    setError("");

    let action;
    if (choice === "excl") {
      action = addExclusions([{ source, pattern: trimmed }], "manual");
    } else if (choice === "ign") {
      action = addIgnoredError({ source, pattern: trimmed, kind, expiresDays: days });
    } else {
      action = Promise.resolve();
    }

    action
      .then(cleanupOldExact)
      .then(onDone)
      .catch((e) => {
        setBusy(false);
        setError("Not saved: " + errorMessage(e));
      });
  };

  return (
    <ConfirmDialog
      show
      title="Handling"
      confirmLabel="Save"
      busy={busy}
      disabled={blocked || unchanged || needsPattern}
      onCancel={onClose}
      onConfirm={save}
      data-testid="handling-dialog"
    >
      <div>
        <PathText dir={isDir}>{path}</PathText>
      </div>
      <Form.Group className="nx-row" role="radiogroup" aria-label="Handling">
        <Form.Check
          type="radio"
          name="handling-choice"
          id="handling-none"
          label="None"
          checked={choice === "none"}
          onChange={() => setChoice("none")}
        />
        <Form.Check
          type="radio"
          name="handling-choice"
          id="handling-excl"
          label="Exclude from backup"
          checked={choice === "excl"}
          onChange={() => setChoice("excl")}
        />
        <Form.Check
          type="radio"
          name="handling-choice"
          id="handling-ign"
          label="Ignore errors"
          checked={choice === "ign"}
          onChange={() => setChoice("ign")}
        />
      </Form.Group>
      {(choice === "excl" || choice === "ign") && (
        <Form.Group>
          <Form.Label>Pattern</Form.Label>
          <Form.Control size="sm" aria-label="Pattern" value={pattern} onChange={(e) => setPattern(e.target.value)} />
        </Form.Group>
      )}
      {choice === "ign" && (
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
      {blocked && (
        <Notice kind="warning" data-testid="handling-blocked">
          {broadExcluded
            ? `Excluded by the broader rule ${status.excludePattern}, which also covers other files -- edit it under Policies instead.`
            : `Covered by a broader ignore rule, which also covers other objects -- edit it under Policies instead.`}
        </Notice>
      )}
      {!blocked && note && <Notice kind="info">{note}</Notice>}
      {error && <Notice kind="error">{error}</Notice>}
    </ConfirmDialog>
  );
}
