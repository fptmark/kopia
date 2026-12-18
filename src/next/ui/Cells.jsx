import React from "react";
import { compactCount, formatAgo, formatCount, formatDateTime, formatLongDateTime, sizeDisplayName } from "../format";
import { use } from "react";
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

/** A file path or pattern, in the code font. */
export function PathText({ children, dir = false, ...rest }) {
  return (
    <span className="nx-path" {...rest}>
      {children}
      {dir ? "/" : ""}
    </span>
  );
}
