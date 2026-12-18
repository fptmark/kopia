import React from "react";
import { LEVEL_LABEL, templateName, templateURL } from "../templates";
import { Chip, Muted } from "../ui";

/**
 * One template, named the same way everywhere: its level and its name ("Global", "Source /home", "Target NAS").
 * It links to the template's editor unless link is false.
 */
export function TemplateChip({ template, repos, link = true, ...rest }) {
  const label =
    template.level === "global" ? "Global" : LEVEL_LABEL[template.level] + " " + templateName(template, repos);
  return (
    <Chip
      className="nx-chip-wide"
      title={label}
      to={link ? templateURL(template.level, template.key) : undefined}
      data-testid="template-chip"
      {...rest}
    >
      {label}
    </Chip>
  );
}

/** The templates a policy uses, as chips; "none" when it uses none. */
export function TemplateChips({ templates, repos, link = true }) {
  if (!templates?.length) {
    return <Muted>none</Muted>;
  }
  return (
    <span className="nx-row" data-testid="template-chips">
      {templates.map((t) => (
        <TemplateChip key={t.level + ":" + (t.key ?? "")} template={t} repos={repos} link={link} />
      ))}
    </span>
  );
}

/** Where one rule came from: the template that wrote it, or "manual" when it was typed in directly. */
export function RuleOrigin({ rule, repos }) {
  return rule.templateLevel ? (
    <TemplateChip template={{ level: rule.templateLevel, key: rule.templateKey ?? "" }} repos={repos} />
  ) : (
    <Muted>manual</Muted>
  );
}
