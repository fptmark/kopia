import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { useNavigate } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { useAction, useLoad, useNotice } from "../hooks";
import { resolveEffectivePolicy, scheduleState } from "../policy/scheduleState";
import { applyTemplateChoices, EditAfter, TemplateChoices } from "../policy/TemplateChoices";
import { repoNameIn } from "../repos";
import { createSource } from "../snapshots";
import { listTemplates, pairCandidates, setPairTemplates } from "../templates";
import { Dialog, Loaded, Muted, NoticeBar } from "../ui";

/**
 * Backs one source up to one more target. Its policy there is made from the templates ticked here (any that do not
 * exist yet can be created, blank or copied); unticking all starts it with none. onAdded gets {repoId, unscheduled}
 * -- unscheduled is true when the new policy has no snapshot schedule, so nothing would back up on its own.
 */
export function AddPairDialog({ source, repoId, repos, onClose, onAdded }) {
  const navigate = useNavigate();
  const templates = useLoad(listTemplates, []);
  const [choices, setChoices] = useState({});
  const [editAfter, setEditAfter] = useState(false);
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const candidates = pairCandidates(source.path, repoId);
  const repoName = repoNameIn(repos, repoId);

  const add = () =>
    run(
      async () => {
        await createSource(repoId, { path: source.path, createSnapshot: false, policy: {} });
        const used = await applyTemplateChoices(candidates, templates.data, choices);
        await setPairTemplates(source.path, repoId, used);
        const effective = await resolveEffectivePolicy(source, repoId).catch(() => null);
        return !!effective && scheduleState(effective.scheduling) === "unscheduled";
      },
      {
        fail: "Not added",
        then: (unscheduled) => {
          if (editAfter) {
            navigate(policyEditorURL(source, "", repoId));
          } else {
            onAdded({ repoId, unscheduled });
          }
        },
      },
    );

  return (
    <Dialog
      title={
        <>
          Add {repoName} to {source.path}
        </>
      }
      onClose={() => !busy && onClose()}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={busy || !templates.data} data-testid="add-pair" onClick={add}>
            Add
          </Button>
        </>
      }
    >
      <NoticeBar notice={notice} />
      <Muted>
        The policy for this source on {repoName} is made from the templates you tick. Untick all to start with none.
      </Muted>
      <Loaded state={templates}>
        {(existing) => (
          <TemplateChoices
            candidates={candidates}
            existing={existing}
            repos={repos}
            value={choices}
            onChange={setChoices}
          />
        )}
      </Loaded>
      <EditAfter what="policy" checked={editAfter} onChange={setEditAfter} />
    </Dialog>
  );
}
