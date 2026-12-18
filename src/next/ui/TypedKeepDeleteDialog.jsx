import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { useAction, useNotice } from "../hooks";
import { Field, TextInput } from "./Form";
import { NoticeBar } from "./Feedback";
import { Dialog } from "./Dialog";

/** Shared shape for "remove something, and choose whether to also delete its data" -- used both for one
 * source's one target (RemoveTargetDialog in Snapshots.jsx) and for an entire target
 * (DeleteRepoDialog in Repository.jsx). Requires typing confirmName before either Keep or Delete enables,
 * since both of these can lose data with a single careless click; manages its own busy/error state so
 * each call site only has to supply the copy and the two async actions. */
export function TypedKeepDeleteDialog({
  title,
  confirmName,
  children,
  keepLabel,
  deleteLabel,
  onKeep,
  onDelete,
  onClose,
  nameTestId,
  keepTestId,
  deleteTestId,
}) {
  const [confirmText, setConfirmText] = useState("");
  const notice = useNotice();
  const { busy, run: runAction } = useAction(notice);

  const matched = confirmText === confirmName;

  const run = (action) => {
    notice.clear();
    return runAction(action, { fail: "" });
  };

  return (
    <Dialog
      title={<>{title}</>}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            Back
          </Button>
          <Button variant="danger" disabled={busy || !matched} data-testid={deleteTestId} onClick={() => run(onDelete)}>
            {deleteLabel}
          </Button>
          <Button variant="primary" disabled={busy || !matched} data-testid={keepTestId} onClick={() => run(onKeep)}>
            {keepLabel}
          </Button>
        </>
      }
      onClose={() => !busy && onClose()}
    >
      <NoticeBar notice={notice} />
      <p>{children}</p>
      <Field label={`Type "${confirmName}" to confirm`}>
        {(id) => (
          <TextInput
            id={id}
            autoFocus
            value={confirmText}
            onChange={(v) => setConfirmText(v)}
            placeholder={confirmName}
            data-testid={nameTestId}
          />
        )}
      </Field>
    </Dialog>
  );
}
