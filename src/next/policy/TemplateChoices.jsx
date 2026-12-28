import React from "react";
import { createTemplate, sameTemplate, templateExists, templateId, templateName } from "../templates";
import { Check, Muted, Select } from "../ui";
import { TemplateChip } from "./TemplateChips";

const DEFAULT_CHOICE = { use: true, copy: false, from: "" };
// Global always applies: it is ticked and cannot be unticked
const choiceOf = (value, t) => {
  const c = value[templateId(t)] ?? DEFAULT_CHOICE;
  return t.level === "global" ? { ...c, use: true } : c;
};

/**
 * Which templates something starts with, as one row per template: a tick to use it, and -- for a template that
 * does not exist yet -- how to create it, blank or copied from another template of the same level. Every dialog
 * that sets up a source, a target or a source on a target shows its templates through this.
 *
 * candidates are the templates on offer ({level, key}), existing is what listTemplates returned, value maps
 * templateId to {use, copy, from} (a template with no entry is ticked and blank) and onChange gets the new map.
 */
export function TemplateChoices({ candidates, existing, repos, value, onChange }) {
  const set = (t, patch) => onChange({ ...value, [templateId(t)]: { ...choiceOf(value, t), ...patch } });

  return (
    <div className="nx-stack" data-testid="template-choices">
      {candidates.map((t) => {
        const id = templateId(t);
        const exists = templateExists(existing, t);
        const c = choiceOf(value, t);
        const donors = existing.filter((x) => x.level === t.level && !sameTemplate(x, t));
        return (
          <div key={id}>
            <Check
              id={"use-" + id}
              checked={c.use}
              disabled={t.level === "global"}
              onChange={(on) => set(t, { use: on })}
              data-testid={"template-use-" + id}
              label={
                <span className="nx-row">
                  <TemplateChip template={t} repos={repos} link={false} />
                  <Muted>{t.level === "global" ? "always applies" : exists ? "exists" : "not created"}</Muted>
                </span>
              }
            />
            {!exists && c.use && (
              <div className="nx-row nx-template-create">
                <Check
                  type="radio"
                  inline
                  id={"blank-" + id}
                  name={"create-" + id}
                  label="Blank"
                  checked={!c.copy}
                  onChange={() => set(t, { copy: false })}
                />
                <Check
                  type="radio"
                  inline
                  id={"copy-" + id}
                  name={"create-" + id}
                  label="Copy from"
                  disabled={donors.length === 0}
                  checked={c.copy}
                  onChange={() => set(t, { copy: true, from: c.from || donors[0].key })}
                />
                {c.copy && (
                  <Select
                    aria-label="Copy from"
                    value={c.from}
                    onChange={(v) => set(t, { from: v })}
                    options={donors.map((d) => [d.key, templateName(d, repos)])}
                  />
                )}
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}

/** The "open it afterwards" tick the template dialogs end with. */
export function EditAfter({ what, ...rest }) {
  return <Check id="edit-after" label={"Edit the " + what + " after adding"} data-testid="edit-after" {...rest} />;
}

/**
 * Creates the ticked templates that do not exist yet (blank or copied) and returns every ticked one as {level, key},
 * ready for setPairTemplates.
 */
export async function applyTemplateChoices(candidates, existing, value) {
  const used = [];
  for (const t of candidates) {
    const c = choiceOf(value, t);
    if (!c.use) {
      continue;
    }
    if (!templateExists(existing, t)) {
      await createTemplate(t.level, t.key, c.copy ? c.from : "");
    }
    used.push({ level: t.level, key: t.key ?? "" });
  }
  return used;
}
