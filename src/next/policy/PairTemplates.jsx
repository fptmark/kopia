import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { useAction, useLoad, useNotice } from "../hooks";
import { useRepoNames } from "../repos";
import {
  createTemplate,
  hasTemplate,
  LEVEL_LABEL,
  loadPair,
  propagatePair,
  sameTemplate,
  setPairTemplates,
  templateId,
} from "../templates";
import { Check, ConfirmDialog, DataTable, Dialog, Loaded, Muted, NoticeBar, StatusBadge } from "../ui";
import { TemplateChip } from "./TemplateChips";

/** What a pair change did, in words, for the notice that follows it. */
export const pairChangeText = (r) =>
  `${r.ruleChanges?.length ?? 0} policies had their rules rewritten and ${r.policyFields?.length ?? 0} settings were set or cleared.`;

/**
 * Re-applies chosen templates to one source on one target. Every template the pair uses starts ticked; only
 * the ticked ones overwrite what they wrote there.
 */
export function PropagatePairDialog({ source, repoId, applied, repos, onClose, onDone }) {
  const [picked, setPicked] = useState(applied);
  const notice = useNotice();
  const { busy, run } = useAction(notice);

  const toggle = (t) => setPicked((p) => (hasTemplate(p, t) ? p.filter((x) => !sameTemplate(x, t)) : [...p, t]));

  return (
    <Dialog
      title="Propagate to this policy"
      onClose={() => !busy && onClose()}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={busy || picked.length === 0}
            data-testid="confirm"
            onClick={() =>
              run(() => propagatePair(source, repoId, picked), {
                ok: (r) => "Re-applied. " + pairChangeText(r),
                fail: "Not propagated",
                then: onDone,
              })
            }
          >
            Re-apply {picked.length === applied.length ? "all" : picked.length}
          </Button>
        </>
      }
    >
      <NoticeBar notice={notice} />
      <p>
        Choose which templates to re-apply. Each one overwrites the settings and rules it wrote here, including ones
        changed by hand. Rules added by hand are kept.
      </p>
      <div className="nx-stack">
        {applied.map((t) => (
          <Check
            key={templateId(t)}
            id={"propagate-" + templateId(t)}
            label={<TemplateChip template={t} repos={repos} link={false} />}
            checked={hasTemplate(picked, t)}
            onChange={() => toggle(t)}
          />
        ))}
      </div>
    </Dialog>
  );
}

/**
 * The templates one source on one target uses -- by name, so each can be added or taken off on its own. Global
 * is always there to add, a Source and a Target template only once created. Taking one off removes exactly the
 * rules and settings it wrote; whatever was set by hand stays.
 */
export function PairTemplates({ source, repoId, onChanged }) {
  const state = useLoad(() => loadPair(source, repoId), [source, repoId]);
  const { repos } = useRepoNames();
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const [removing, setRemoving] = useState(null);
  const [propagating, setPropagating] = useState(false);

  const changed = () => {
    state.reload();
    onChanged?.();
  };

  const applyList = (data, t, on) => {
    const next = data.templates.filter((x) => x.applied && !sameTemplate(x, t));
    return on ? [...next, t] : next;
  };

  return (
    <Loaded state={state}>
      {(data) => {
        const applied = data.templates.filter((t) => t.applied);
        const columns = [
          {
            id: "template",
            header: "Template",
            cell: (t) => <TemplateChip template={t} repos={repos} />,
          },
          {
            id: "level",
            header: "Level",
            cell: (t) => <Muted>{LEVEL_LABEL[t.level]}</Muted>,
          },
          {
            id: "state",
            header: "State",
            cell: (t) =>
              t.applied ? (
                <StatusBadge kind="ok">In use</StatusBadge>
              ) : t.exists ? (
                <StatusBadge kind="neutral">Not used</StatusBadge>
              ) : (
                <StatusBadge kind="neutral">Not created</StatusBadge>
              ),
          },
          {
            id: "actions",
            header: "",
            align: "end",
            cell: (t) =>
              t.applied ? (
                <Button size="sm" variant="secondary" disabled={busy} onClick={() => setRemoving(t)}>
                  Remove
                </Button>
              ) : t.exists ? (
                <Button
                  size="sm"
                  variant="primary"
                  disabled={busy}
                  onClick={() =>
                    run(() => setPairTemplates(source, repoId, applyList(data, t, true)), {
                      ok: (r) => "Added. " + pairChangeText(r),
                      fail: "Not added",
                      then: changed,
                    })
                  }
                >
                  Add
                </Button>
              ) : (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={busy}
                  onClick={() =>
                    run(
                      async () => {
                        await createTemplate(t.level, t.key);
                        return setPairTemplates(source, repoId, applyList(data, t, true));
                      },
                      { ok: "Template created and added.", fail: "Not created", then: changed },
                    )
                  }
                >
                  Create and add
                </Button>
              ),
          },
        ];

        return (
          <div className="nx-stack" data-testid="pair-templates">
            <div className="nx-help">
              This policy is made from the templates it uses; the most specific one wins a setting both set. Add or
              remove a template here, or re-apply some of them after you edit them.
            </div>
            <NoticeBar notice={notice} />
            <DataTable
              label="templates"
              data={data.templates}
              columns={columns}
              getRowId={(t) => templateId(t)}
              paged={false}
              compact
            />
            <div>
              <Button
                variant="secondary"
                disabled={applied.length === 0 || busy}
                data-testid="propagate-pair"
                onClick={() => setPropagating(true)}
              >
                Propagate…
              </Button>
            </div>
            <ConfirmDialog
              show={!!removing}
              title="Remove this template from the policy?"
              confirmLabel="Remove"
              danger
              busy={busy}
              onCancel={() => setRemoving(null)}
              onConfirm={() =>
                run(() => setPairTemplates(source, repoId, applyList(data, removing, false)), {
                  ok: (r) => "Removed. " + pairChangeText(r),
                  fail: "Not removed",
                  then: changed,
                }).then(() => setRemoving(null))
              }
            >
              {removing && (
                <p>
                  <TemplateChip template={removing} repos={repos} link={false} /> stops applying here. The rules and
                  settings it wrote are removed (settings fall back to the other templates); anything set by hand stays.
                  The template itself is not changed.
                </p>
              )}
            </ConfirmDialog>
            {propagating && (
              <PropagatePairDialog
                source={source}
                repoId={repoId}
                applied={applied}
                repos={repos}
                onClose={() => setPropagating(false)}
                onDone={() => {
                  setPropagating(false);
                  changed();
                }}
              />
            )}
          </div>
        );
      }}
    </Loaded>
  );
}
