import React from "react";
import { Notice } from "./Feedback";
import { Page } from "./Page";

/**
 * What a page of one Target's data shows when its address doesn't say which Target. There is no default Target to
 * fall back to, so it says so instead of guessing.
 */
export function NoTarget({
  children = "This address doesn't say which target to show. Open it from Sources, Tasks or Snapshots instead.",
}) {
  return (
    <Page title="Which target?">
      <Notice kind="error">{children}</Notice>
    </Page>
  );
}
