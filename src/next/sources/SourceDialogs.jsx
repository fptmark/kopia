import React, { useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import { policyEditorURL } from "../../utils/policyutil";
import { generateSTPolicy } from "../exclusions";
import { useAction, useNotice } from "../hooks";
import { removePolicy, resolveEffectivePolicy, scheduleState } from "../policy/scheduleState";
import { repoLabel, repoNameIn } from "../repos";
import { createSource, forgetSource, lastPathSegment, unassignSource } from "../snapshots";
import { Check, DataTable, Dialog, Field, FromLink, NoticeBar, TextInput, TypedKeepDeleteDialog } from "../ui";

/** Removing one target from a source -- used both directly (a sub-row's own Delete button) and as the
 * per-target confirmation step AssignReposDialog walks through when it removes several at once. Always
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

// policyChoice sentinels. Plain strings would collide with a real repo id (Kopia's legacy/first-registered
// repo is literally id "default"), so these are unique symbols instead.
const TARGET_DEFAULT = Symbol("target-default"); // clear to that target's own default (host/user/global) policy
const GENERATE = Symbol("generate"); // (re-)seed from the Global/Source/Target policy templates
const KEEP = Symbol("keep"); // already-assigned only: leave this target's policy and rules untouched

const rowLabel = (rowId) => {
  switch (rowId) {
    case GENERATE:
      return "Generate from templates";
    case TARGET_DEFAULT:
      return "Existing policies";
    case KEEP:
      return "Keep as is";
    default:
      return String(rowId);
  }
};

/** Lets the user add or remove which targets back up an already-created source. Removing a target --
 * even the last one -- only ever unassigns it (through RemoveTargetDialog, one at a time so each gets its
 * own Keep/Delete choice); it never deletes the source itself, which can have zero targets and keep
 * existing. Deleting the source is DeleteSourceDialog's own, separate action. */
export function AssignReposDialog({ group, repos, onClose, onSaved }) {
  const original = useMemo(() => group.repos.map((r) => r.repoId), [group]);
  const [selected, setSelected] = useState(original);
  const [removeQueue, setRemoveQueue] = useState(null); // repoIds still to confirm removal of, one at a time
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  // Per-target policy choice: GENERATE, TARGET_DEFAULT, or (already-assigned only) KEEP. Explicit picks
  // only; effectiveChoice below supplies the default for anything not yet touched, so there's nothing to
  // migrate when a target moves between "added" and "already assigned" as selected changes.
  const [policyChoice, setPolicyChoiceState] = useState({});
  const setPolicyChoice = (id, value) => setPolicyChoiceState((p) => ({ ...p, [id]: value }));
  // A newly-added target defaults to GENERATE (there's no longer a "which peer to copy" question --
  // templates are the one deterministic answer); an already-assigned one defaults to KEEP, unchanged.
  const effectiveChoice = (id) => policyChoice[id] ?? (original.includes(id) ? KEEP : GENERATE);
  // Targets just added that turned out to have no snapshot schedule at all -- told to the user once
  // creation succeeds, dismissibly, rather than silently leaving them unprotected (see scheduleState).
  const [scheduleWarnings, setScheduleWarnings] = useState(null);

  const toggle = (id) => setSelected((sel) => (sel.includes(id) ? sel.filter((x) => x !== id) : [...sel, id]));

  const added = selected.filter((id) => !original.includes(id));
  const policyRows = [GENERATE, TARGET_DEFAULT, KEEP];

  const finish = () => {
    notice.clear();
    return run(
      async () => {
        await Promise.all(
          added.map(async (id) => {
            await createSource(id, { path: group.source.path, createSnapshot: false, policy: {} });
            if (effectiveChoice(id) === GENERATE) {
              await generateSTPolicy(group.source.path, id);
            }
          }),
        );

        // Already-assigned targets the user explicitly moved off KEEP.
        const reassigned = original.filter((id) => selected.includes(id) && effectiveChoice(id) !== KEEP);
        await Promise.all(
          reassigned.map(async (id) => {
            if (effectiveChoice(id) === TARGET_DEFAULT) {
              await removePolicy(group.source, id);
              return;
            }
            await generateSTPolicy(group.source.path, id);
          }),
        );

        const unscheduled = [];
        for (const id of added) {
          const effective = await resolveEffectivePolicy(group.source, id).catch(() => null);
          if (effective && scheduleState(effective.scheduling) === "unscheduled") {
            unscheduled.push(id);
          }
        }

        return unscheduled;
      },
      {
        fail: "",
        then: (unscheduled) => {
          if (unscheduled.length > 0) {
            setScheduleWarnings(unscheduled);
          } else {
            onSaved();
            onClose();
          }
        },
      },
    );
  };

  const save = () => {
    const toRemove = original.filter((id) => !selected.includes(id));
    if (toRemove.length === 0) {
      finish();
    } else {
      setRemoveQueue(toRemove);
    }
  };

  if (removeQueue) {
    const id = removeQueue[0];
    const repoName = repoNameIn(repos, id);
    return (
      <RemoveTargetDialog
        key={id}
        source={group.source}
        repoId={id}
        repoName={repoName}
        onClose={() => setRemoveQueue(null)}
        onRemoved={() => {
          const rest = removeQueue.slice(1);
          if (rest.length === 0) {
            setRemoveQueue(null);
            finish();
          } else {
            setRemoveQueue(rest);
          }
        }}
      />
    );
  }

  if (scheduleWarnings) {
    return (
      <Dialog
        title="No snapshot schedule"
        footer={
          <>
            <Button
              variant="secondary"
              onClick={() => {
                onSaved();
                onClose();
              }}
            >
              Not now
            </Button>
          </>
        }
        onClose={() => {
          onSaved();
          onClose();
        }}
      >
        <p>
          {scheduleWarnings.length === 1 ? "This target has" : "These targets have"} no snapshot schedule configured --
          nothing will back up automatically until one is set.
        </p>
        <div className="nx-stack">
          {scheduleWarnings.map((id) => {
            const name = repoNameIn(repos, id);
            return (
              <span key={id} className="nx-inline">
                <strong>{name}</strong>
                <FromLink
                  to={policyEditorURL(group.source, "scheduling", id)}
                  onClick={() => {
                    onSaved();
                    onClose();
                  }}
                >
                  Set schedule
                </FromLink>
              </span>
            );
          })}
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog
      title={<>Targets for {group.source.path}</>}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={busy} data-testid="assign-save" onClick={save}>
            Save
          </Button>
        </>
      }
      onClose={onClose}
    >
      <NoticeBar notice={notice} />
      <div className="nx-stack">
        <div>
          <h3 className="fs-6">Targets</h3>
          <div className="nx-stack">
            {repos.map((r) => (
              <Check
                key={r.id}
                id={"assign-repo-" + r.id}
                label={
                  <span style={{ display: "flex", flexDirection: "column" }}>
                    <span>{repoLabel(r)}</span>
                    {r.description && <span className="nx-muted small">{r.description}</span>}
                  </span>
                }
                checked={selected.includes(r.id)}
                onChange={() => toggle(r.id)}
                data-testid={"assign-repo-check-" + r.id}
              />
            ))}
          </div>
        </div>
        {selected.length > 0 && (
          <div>
            <h3 className="fs-6">Policy</h3>
            <DataTable
              label="policy per target"
              data={policyRows}
              getRowId={rowLabel}
              columns={[
                {
                  id: "choice",
                  header: "",
                  cell: (rowId) => <span className="nx-muted small">{rowLabel(rowId)}</span>,
                },
                ...selected.map((colId) => ({
                  id: colId,
                  header: repoNameIn(repos, colId),
                  align: "center",
                  // KEEP only means something for a target that already has a policy to keep.
                  cell: (rowId) =>
                    rowId === KEEP && !original.includes(colId) ? null : (
                      <Check
                        type="radio"
                        name={"policy-col-" + colId}
                        checked={effectiveChoice(colId) === rowId}
                        onChange={() => setPolicyChoice(colId, rowId)}
                        data-testid={"assign-policy-" + colId + "-" + rowLabel(rowId)}
                      />
                    ),
                })),
              ]}
              paged={false}
              compact
            />
          </div>
        )}
      </div>
    </Dialog>
  );
}
