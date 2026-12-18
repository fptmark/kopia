import React from "react";
import { EXPIRY_CHOICES, KIND_LABELS } from "../../utils/ignoredErrors";
import { FieldRow, InlineLabel, Select } from "./Form";

/** Which kind of error an Ignore-errors rule covers (any kind, or one of the known ones). */
export function ErrorKindSelect({ kind, onChange }) {
  return (
    <Select
      size="sm"
      className="nx-w-auto"
      aria-label="Error kind"
      value={kind}
      onChange={onChange}
      options={[["", "any kind"], ...Object.entries(KIND_LABELS)]}
    />
  );
}

/** How long an Ignore-errors rule lasts, in days (0 = forever). */
export function IgnoreForSelect({ days, onChange }) {
  return (
    <Select
      size="sm"
      className="nx-w-auto"
      aria-label="Ignore for"
      value={days}
      onChange={(v) => onChange(Number(v))}
      options={EXPIRY_CHOICES.map((c) => ({ value: c.days, label: c.label }))}
    />
  );
}

/** "Error kind [..] Ignore for [..]": the options of an Ignore-errors rule, labelled, in one row. */
export function IgnoreFields({ kind, onKind, days, onDays }) {
  return (
    <FieldRow>
      {onKind && (
        <>
          <InlineLabel>Error kind</InlineLabel>
          <ErrorKindSelect kind={kind} onChange={onKind} />
        </>
      )}
      <InlineLabel>Ignore for</InlineLabel>
      <IgnoreForSelect days={days} onChange={onDays} />
    </FieldRow>
  );
}
