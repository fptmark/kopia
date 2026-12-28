import React from "react";
import Button from "react-bootstrap/Button";
import { openSnapshotFile } from "../browse";
import { copyText } from "../format";
import { useAction, useNotice } from "../hooks";
import { NoticeText } from "../ui";

/**
 * What can be done with one file of a snapshot, without restoring it: open it in its application, show it in the
 * file manager, or copy where it came from. Open and Show take it out of the snapshot on the machine Kopia runs on.
 */
export function FileActions({ entry, repoID, path }) {
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const open = (reveal) => () =>
    run(() => openSnapshotFile(entry.obj, entry.name, repoID, reveal), { fail: "Not opened" });

  return (
    <span className="nx-inline">
      <Button size="sm" variant="link" disabled={busy} onClick={open(false)} data-testid="open-file">
        Open
      </Button>
      <Button size="sm" variant="link" disabled={busy} onClick={open(true)} data-testid="show-file">
        Show in folder
      </Button>
      <Button size="sm" variant="link" title={path} onClick={() => copyText(path)} data-testid="copy-path">
        Copy path
      </Button>
      <NoticeText notice={notice} />
    </span>
  );
}
