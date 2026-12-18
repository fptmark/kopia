import React from "react";
import Button from "react-bootstrap/Button";
import { Dialog } from "./Dialog";

/** Asks before something that changes data. danger makes the confirm button red. */
export function ConfirmDialog({
  show,
  title,
  children,
  confirmLabel = "OK",
  cancelLabel = "Cancel",
  danger = false,
  busy = false,
  disabled = false,
  onConfirm,
  onCancel,
  ...rest
}) {
  return (
    <Dialog
      title={title}
      footer={
        <>
          <Button variant="secondary" onClick={onCancel}>
            {cancelLabel}
          </Button>
          <Button
            variant={danger ? "danger" : "primary"}
            onClick={onConfirm}
            disabled={busy || disabled}
            data-testid="confirm"
          >
            {confirmLabel}
          </Button>
        </>
      }
      show={show}
      onClose={onCancel}
      {...rest}
    >
      {children}
    </Dialog>
  );
}
