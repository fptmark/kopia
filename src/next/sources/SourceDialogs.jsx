import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { useAction, useNotice } from "../hooks";
import { repoLabel } from "../repos";
import { forgetSource, lastPathSegment, unassignSource } from "../snapshots";
import { Check, Dialog, Field, NoticeBar, TextInput, TypedKeepDeleteDialog } from "../ui";

/** Removing one target from a source -- used both directly (a sub-row's own Delete button) and as the
 * per-target confirmation step the Targets dialog (TargetsDialog) opens. Always
 * scoped to exactly one target: it never touches the source's own record (see DeleteSourceDialog for
 * that, a distinct action). */
export function RemoveTargetDialog({ source, repoId, repoName, onClose, onRemoved }) {
  const confirmName = lastPathSegment(source.path);

  return (
    <TypedKeepDeleteDialog
      title={`Remove ${repoName}`}
      confirmName={confirmName}
      onClose={onClose}
      keepLabel="Keep data there"
      deleteLabel="Delete data there"
      nameTestId="confirm-remove-target-name"
      keepTestId="remove-target-keep"
      deleteTestId="remove-target-delete"
      onKeep={() => unassignSource(repoId, source, true).then(onRemoved)}
      onDelete={() => unassignSource(repoId, source, false).then(onRemoved)}
    >
      Stop backing up this source to {repoName}. This only affects {repoName} -- the source stays assigned to any other
      target, even if this is the last one. Keep what has already been snapshotted there (no new snapshot will ever be
      taken there again), or delete its snapshot record now -- the space itself is freed by the next maintenance
      cleanup, not instantly (a cleanup is nudged to run right away, but a safety delay still applies).
    </TypedKeepDeleteDialog>
  );
}

/** Deletes a source entirely, across every target it's currently assigned to -- distinct from removing one
 * target (RemoveTargetDialog), which leaves the source itself (and its other targets) untouched even when
 * it's the last one. A checkbox per currently-assigned target decides, independently, whether that
 * target's data is also deleted or just left as-is; a source with no targets right now shows a plain
 * confirmation since there's nothing per-target to decide. */
export function DeleteSourceDialog({ group, onClose, onSaved }) {
  const targets = group.repos;
  const [deleteData, setDeleteData] = useState(() => new Set());
  const [confirmText, setConfirmText] = useState("");
  const notice = useNotice();
  const { busy, run } = useAction(notice);

  const confirmName = lastPathSegment(group.source.path);
  const matched = confirmText === confirmName;

  const toggle = (id) =>
    setDeleteData((s) => {
      const next = new Set(s);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });

  const confirm = () => {
    notice.clear();
    return run(
      async () => {
        await Promise.all(targets.map((r) => unassignSource(r.repoId, group.source, !deleteData.has(r.repoId))));
        await forgetSource(group.source);
      },
      {
        fail: "",
        then: () => {
          onSaved();
          onClose();
        },
      },
    );
  };

  return (
    <Dialog
      title="Delete source"
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button variant="danger" disabled={busy || !matched} data-testid="delete-source-confirm" onClick={confirm}>
            Delete source
          </Button>
        </>
      }
      onClose={() => !busy && onClose()}
    >
      <NoticeBar notice={notice} />
      <p className="nx-muted small">{group.source.path}</p>
      <p>Removes this source entirely, not just one target.</p>
      {targets.length === 0 ? (
        <p className="nx-muted small">
          This source has no targets assigned. Deleting it just removes the row from the Sources list.
        </p>
      ) : (
        <div className="nx-stack">
          {targets.map((r) => (
            <Check
              key={r.repoId}
              id={"delete-target-" + r.repoId}
              label={
                <span style={{ display: "flex", flexDirection: "column" }}>
                  <span>Also delete the snapshot data on {repoLabel(r)}</span>
                  <span className="nx-muted small">unchecked keeps what is already there</span>
                </span>
              }
              checked={deleteData.has(r.repoId)}
              onChange={() => toggle(r.repoId)}
              data-testid={"delete-target-check-" + r.repoId}
            />
          ))}
        </div>
      )}
      <Field label={`Type "${confirmName}" to confirm`}>
        {(id) => (
          <TextInput
            id={id}
            autoFocus
            value={confirmText}
            onChange={(v) => setConfirmText(v)}
            placeholder={confirmName}
            data-testid="confirm-delete-source-name"
          />
        )}
      </Field>
    </Dialog>
  );
}
