import React from "react";
import Button from "react-bootstrap/Button";

/** What can be done with a mounted snapshot: view it in the file manager, or unmount it. */
export function MountButtons({ path, busy, onView, onUnmount }) {
  return (
    <>
      <Button size="sm" variant="primary" disabled={busy} title={path} onClick={onView} data-testid="view-mount">
        View snapshot
      </Button>
      <Button size="sm" variant="secondary" disabled={busy} onClick={onUnmount}>
        Unmount
      </Button>
    </>
  );
}
