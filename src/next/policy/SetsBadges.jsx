import React from "react";
import { Link } from "react-router";
import { StatusBadge } from "../ui";

/** The chips naming what a policy level sets (see setSections); each opens that tab of the level's editor,
 * at the address editorURL(tabId) gives. A section with no tab yet is a plain chip. */
export function SetsBadges({ sections, editorURL }) {
  return (
    <span className="nx-row" data-testid="sets">
      {sections.map((s) =>
        s.id ? (
          <Link key={s.key} className="nx-badge neutral" to={editorURL(s.id)}>
            {s.label}
          </Link>
        ) : (
          <StatusBadge key={s.key} kind="neutral">
            {s.label}
          </StatusBadge>
        ),
      )}
    </span>
  );
}
