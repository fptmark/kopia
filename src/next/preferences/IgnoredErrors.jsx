import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import { EXPIRY_CHOICES, KIND_LABELS, addIgnoredError, listIgnoredErrors, removeIgnoredError } from "../../utils/ignoredErrors";
import { errorMessage } from "../api";
import { loadExclusions } from "../exclusions";
import { useLoad } from "../hooks";
import { PatternKind } from "../pages/Exclusions";
import { CountText, DataTable, DateTimeText, Loaded, Notice, PathText, StatusBadge, Toolbar } from "../ui";

/** Pattern box (same syntax Exclude uses) plus the two Ignore-only fields: which kind of error, and for how
 * long. Lets a pattern be ignored pre-emptively, not only reactively from a snapshot's failed files. */
function AddIgnoreRule({ sources, onAdded }) {
  const [source, setSource] = useState("");
  const [pattern, setPattern] = useState("");
  const [kind, setKind] = useState("");
  const [days, setDays] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const trimmed = pattern.trim();

  const add = (e) => {
    e.preventDefault();
    if (!trimmed) {
      return;
    }
    setBusy(true);
    setError("");
    addIgnoredError({ source, pattern: trimmed, kind, expiresDays: days })
      .then(() => {
        setPattern("");
        onAdded();
      })
      .catch((err) => setError(errorMessage(err)))
      .finally(() => setBusy(false));
  };

  return (
    <div>
      <Form onSubmit={add}>
        <Toolbar>
          <Toolbar.Group label="Add a rule" grow>
            {sources.length > 0 && (
              <Form.Select size="sm" aria-label="Source" value={source} onChange={(e) => setSource(e.target.value)}>
                <option value="">Any source</option>
                {sources.map((s) => (
                  <option key={s.path} value={s.path}>
                    {s.path}
                  </option>
                ))}
              </Form.Select>
            )}
            <Form.Control
              size="sm"
              className="nx-search"
              placeholder="node_modules/   or   /Library/Caches/plugin.cache"
              aria-label="Pattern"
              value={pattern}
              onChange={(e) => setPattern(e.target.value)}
            />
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
            <Button size="sm" variant="primary" type="submit" disabled={!trimmed || busy}>
              Add rule
            </Button>
          </Toolbar.Group>
        </Toolbar>
      </Form>
      {trimmed && (
        <div className="nx-help" data-testid="pattern-hint">
          <PatternKind pattern={trimmed} />
        </div>
      )}
      {error && <Notice kind="error">{error}</Notice>}
    </div>
  );
}

/** The errors that are not reported, one rule per row, with a form to add one for a pattern that hasn't
 * necessarily failed yet (one is also added automatically from a snapshot's failed files). */
export function IgnoredErrors() {
  const state = useLoad(listIgnoredErrors, []);
  const sourcesState = useLoad(() => loadExclusions().then((d) => d.sources || []), []);
  const [message, setMessage] = useState("");

  const remove = (r) =>
    removeIgnoredError(r.id)
      .then(state.reload)
      .catch((e) => setMessage("Not removed: " + errorMessage(e)));

  return (
    <div data-testid="ignored-errors">
      {message && (
        <Notice kind="error" onClose={() => setMessage("")}>
          {message}
        </Notice>
      )}
      <AddIgnoreRule sources={sourcesState.data || []} onAdded={state.reload} />
      <Loaded state={state}>
        {(rules) => (
          <DataTable
            label="ignored errors"
            data={rules}
            getRowId={(r) => r.id}
            emptyText="No errors are ignored."
            initialSort={{ id: "added", desc: true }}
            columns={[
              {
                id: "source",
                header: "Source",
                accessor: (r) => r.source || "",
                cell: (r) => (r.source ? <PathText>{r.source}</PathText> : "Any"),
              },
              {
                id: "pattern",
                header: "Pattern",
                accessor: (r) => r.pattern,
                cell: (r) => <PathText>{r.pattern}</PathText>,
              },
              {
                id: "matches",
                header: "Matches",
                accessor: (r) => r.pattern,
                cell: (r) => <PatternKind pattern={r.pattern} />,
              },
              {
                id: "kind",
                header: "Error",
                accessor: (r) => r.kind || "",
                cell: (r) => (r.kind ? KIND_LABELS[r.kind] || r.kind : "any"),
              },
              {
                id: "hides",
                header: "Hides now",
                align: "end",
                accessor: (r) => (r.expired ? -1 : r.hides),
                cell: (r) => (r.expired ? "—" : <CountText n={r.hides} />),
              },
              {
                id: "added",
                header: "Added",
                accessor: (r) => r.created,
                cell: (r) => <DateTimeText value={r.created} />,
              },
              {
                id: "until",
                header: "Until",
                accessor: (r) => r.expires || "9999",
                cell: (r) =>
                  !r.expires ? (
                    "Never"
                  ) : r.expired ? (
                    <StatusBadge kind="neutral">expired</StatusBadge>
                  ) : (
                    <DateTimeText value={r.expires} />
                  ),
              },
              {
                id: "remove",
                header: "",
                align: "end",
                cell: (r) => (
                  <Button
                    size="sm"
                    variant="secondary"
                    aria-label={"Remove the rule for " + r.pattern}
                    onClick={() => remove(r)}
                  >
                    Remove
                  </Button>
                ),
              },
            ]}
          />
        )}
      </Loaded>
    </div>
  );
}
