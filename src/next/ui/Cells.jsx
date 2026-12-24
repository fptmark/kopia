import React from "react";
import { compactCount, formatAgo, formatCount, formatDateTime, formatLongDateTime, sizeDisplayName } from "../format";
import { use } from "react";
import { Link } from "react-router";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";

/** Quiet text for "nothing here": a dash by default, or a short word ("never", "none yet"). */
export function Muted({ children = "—", ...rest }) {
  return (
    <span className="nx-muted" {...rest}>
      {children}
    </span>
  );
}

/** One kind of status with one color, everywhere: added, removed, modified, ok, warning, error, running, info, neutral. */
export function StatusBadge({ kind = "neutral", children, ...rest }) {
  return (
    <span className={"nx-badge " + kind} {...rest}>
      {children ?? kind}
    </span>
  );
}

/** The warning mark that can sit in a chip or a table cell, hover for what it means. */
export function ChipHint({ children = "⚠", ...rest }) {
  return (
    <span className="nx-chip-hint" {...rest}>
      {children}
    </span>
  );
}

/** An asterisk for something worth knowing that is not a problem (no schedule, nothing verifies it automatically):
 * uncolored, hover for the note. ChipHint is for what may need attention. */
export function ChipNote({ children = "*", ...rest }) {
  return (
    <span className="nx-chip-hint nx-chip-note" {...rest}>
      {children}
    </span>
  );
}

/**
 * A small pill naming something (a source, a target). kind colors it (ok, warn, err, unset, unresolved);
 * dot puts a status dot in front; hint shows a warning triangle (may need attention); note shows an asterisk
 * (just a note); to makes it a link.
 */
export function Chip({ kind, dot = false, hint = false, note = false, to, className: extra, children, ...rest }) {
  const className = "nx-chip" + (kind ? " nx-chip-" + kind : "") + (extra ? " " + extra : "");
  const body = (
    <>
      {dot && <span className="nx-chip-dot" aria-hidden="true" />}
      {children}
      {note && <ChipNote aria-hidden="true" />}
      {hint && <ChipHint aria-hidden="true" />}
    </>
  );
  return to ? (
    <Link className={className} to={to} {...rest}>
      {body}
    </Link>
  ) : (
    <span className={className} {...rest}>
      {body}
    </span>
  );
}

/** A byte size in the unit base the user picked in Preferences. */
export function SizeText({ bytes, ...rest }) {
  const { bytesStringBase2 } = use(UIPreferencesContext);
  if (bytes === undefined || bytes === null) {
    return <Muted />;
  }
  return (
    <span className="nx-num" title={formatCount(bytes) + " bytes"} {...rest}>
      {sizeDisplayName(bytes, !!bytesStringBase2)}
    </span>
  );
}

/** A count as 1.3M, with the whole number on hover. */
export function CountText({ n, ...rest }) {
  if (n === undefined || n === null) {
    return <Muted />;
  }
  return (
    <span className="nx-num" title={formatCount(n)} {...rest}>
      {compactCount(n)}
    </span>
  );
}

/** A date and time; ago shows "3 h ago" instead, with the date on hover. */
export function DateTimeText({ value, ago = false, long = false, ...rest }) {
  use(UIPreferencesContext); // so a change of date format redraws
  if (!value) {
    return <Muted />;
  }
  return (
    <span className="nx-num nx-date" title={ago ? formatDateTime(value) : undefined} {...rest}>
      {long ? formatLongDateTime(value) : ago ? formatAgo(value) : formatDateTime(value)}
    </span>
  );
}

/** A file path or pattern, in the code font. wrap lets a long path break after a "/", for a table cell that must shrink. */
export function PathText({ children, dir = false, wrap = false, ...rest }) {
  const text =
    wrap && typeof children === "string"
      ? children.split("/").flatMap((part, i, all) => [part, i < all.length - 1 ? "/" : "", <wbr key={i} />])
      : children;
  return (
    <span className="nx-path" {...rest}>
      {text}
      {dir ? "/" : ""}
    </span>
  );
}
