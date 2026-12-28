import React from "react";
import Button from "react-bootstrap/Button";
import { copyText } from "../format";

/** What can be done with a mounted snapshot: copy its path, open it in the file manager (desktop app), unmount it. */
export function MountButtons({ path, busy, onUnmount }) {
  return (
    <>
      <Button size="sm" variant="secondary" onClick={() => copyText(path)} data-testid="copy-path-button">
        Copy
      </Button>
      {window.kopiaUI && (
        <Button size="sm" variant="secondary" onClick={() => window.kopiaUI.browseDirectory(path)}>
          Open
        </Button>
      )}
      <Button size="sm" variant="secondary" disabled={busy} onClick={onUnmount}>
        Unmount
      </Button>
    </>
  );
}
