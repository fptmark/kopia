import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import Modal from "react-bootstrap/Modal";
import { errorMessage } from "../api";
import { Field } from "./Form";
import { Notice } from "./Feedback";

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
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(null);

  const matched = confirmText === confirmName;

  const run = async (action) => {
    setBusy(true);
    setError(null);
    try {
      await action();
    } catch (e) {
      setBusy(false);
      setError(errorMessage(e));
    }
  };

  return (
    <Modal show onHide={() => !busy && onClose()}>
      <Modal.Header closeButton>
        <Modal.Title as="h2" className="fs-5">
          {title}
        </Modal.Title>
      </Modal.Header>
      <Modal.Body>
        {error && (
          <Notice kind="error" onClose={() => setError(null)}>
            {error}
          </Notice>
        )}
        <p>{children}</p>
        <Field label={`Type "${confirmName}" to confirm`}>
          {(id) => (
            <Form.Control
              id={id}
              autoFocus
              value={confirmText}
              onChange={(e) => setConfirmText(e.target.value)}
              placeholder={confirmName}
              data-testid={nameTestId}
            />
          )}
        </Field>
      </Modal.Body>
      <Modal.Footer>
        <Button variant="secondary" disabled={busy} onClick={onClose}>
          Back
        </Button>
        <Button variant="danger" disabled={busy || !matched} data-testid={deleteTestId} onClick={() => run(onDelete)}>
          {deleteLabel}
        </Button>
        <Button variant="primary" disabled={busy || !matched} data-testid={keepTestId} onClick={() => run(onKeep)}>
          {keepLabel}
        </Button>
      </Modal.Footer>
    </Modal>
  );
}
