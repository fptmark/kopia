import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { useAction, useLoad, useNotice } from "../hooks";
import { useRepoNames } from "../repos";
import { createTemplate, LEVEL_LABEL, loadPair, sameTemplate, setPairTemplates, templateId } from "../templates";
import { ConfirmDialog, DataTable, Loaded, Muted, NoticeBar, StatusBadge } from "../ui";
import { TemplateChip } from "./TemplateChips";

/**
 * The templates one source on one target follows -- by name, so each can be added or taken off on its own. Global
 * always applies; a Source and a Target template can be used once created. Nothing is copied: the policy reads them
 * live, so a template changed later reaches it at once.
 */
export function PairTemplates({ source, repoId, onChanged }) {
  const state = useLoad(() => loadPair(source, repoId), [source, repoId]);
  const { repos } = useRepoNames();
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const [removing, setRemoving] = useState(null);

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
              t.level === "global" ? (
                <StatusBadge kind="ok">Always used</StatusBadge>
              ) : t.applied ? (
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
              t.level === "global" ? null : t.applied ? (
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
                      ok: "Added.",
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
              This policy follows the templates it uses, live; the most specific one wins a setting both set. Global
              always applies. Add or take off a Source or Target template here.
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
            <ConfirmDialog
              show={!!removing}
              title="Remove this template from the policy?"
              confirmLabel="Remove"
              danger
              busy={busy}
              onCancel={() => setRemoving(null)}
              onConfirm={() =>
                run(() => setPairTemplates(source, repoId, applyList(data, removing, false)), {
                  ok: "Removed.",
                  fail: "Not removed",
                  then: changed,
                }).then(() => setRemoving(null))
              }
            >
              {removing && (
                <p>
                  <TemplateChip template={removing} repos={repos} link={false} /> stops applying here; settings fall
                  back to the other templates. The template itself is not changed.
                </p>
              )}
            </ConfirmDialog>
          </div>
        );
      }}
    </Loaded>
  );
}
