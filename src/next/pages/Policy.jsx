import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { useLocation, useNavigate } from "react-router";
import { policyEditorURL, sourceQueryStringParams } from "../../utils/policyutil";
import { api } from "../api";
import { repoOf } from "../browse";
import { useAction, useLoad, useNotice } from "../hooks";
import { PolicyFields } from "../policy/PolicyFields";
import { PolicyTargetPicker, sourceRelationship } from "../policy/PolicyTargetPicker";
import { usePolicy } from "../policy/usePolicy";
import { resolveEffectivePolicy, scheduleState } from "../policy/scheduleState";
import { repoNameIn, useRepoNames } from "../repos";
import { repoPath } from "../repository";
import { sourceString } from "../snapshots";
import { Chip, CliCommand, ConfirmDialog, Dialog, Loading, NoTarget, Notice, NoticeBar, Page } from "../ui";

function targetFromSearch(search) {
  const q = new URLSearchParams(search);
  return { host: q.get("host") ?? "", userName: q.get("userName") ?? "", path: q.get("path") ?? "" };
}

/**
 * The breadcrumb trail for a path-type target: Policies, the owning source, then one crumb per subfolder
 * segment -- every ancestor a link back to its own policy, the last one the current page. A path that is a
 * source's own root, or isn't under any known source, gets just itself after Policies.
 */
function pathTrail(base, target, owner, isSourceRoot, repoID) {
  if (isSourceRoot || !owner) {
    return [...base, { label: target.path }];
  }
  const rest = target.path.slice(owner.path.length).replace(/^\/+/, "").split("/").filter(Boolean);
  const crumbs = [{ label: owner.path, to: policyEditorURL(owner, undefined, repoID) }];
  rest.forEach((seg, i) => {
    const last = i === rest.length - 1;
    const path = owner.path + "/" + rest.slice(0, i + 1).join("/");
    crumbs.push(last ? { label: seg } : { label: seg, to: policyEditorURL({ ...owner, path }, undefined, repoID) });
  });
  return [...base, ...crumbs];
}

/**
 * The settings of one policy: what it says, and what ends up in effect for it. A policy belongs to one source on
 * one Target, and the address names both (the source, and ?repo= for the Target) -- there is no default Target
 * and no policy that belongs to no source.
 */
export function Policy() {
  const location = useLocation();
  const repoID = repoOf(location.search);
  return repoID && targetFromSearch(location.search).path ? (
    <PolicyOf repoID={repoID} />
  ) : (
    <NoTarget>This address doesn't say which source and target the policy is for.</NoTarget>
  );
}

function PolicyOf({ repoID }) {
  const location = useLocation();
  const navigate = useNavigate();
  const target = targetFromSearch(location.search);
  const requestedSection = new URLSearchParams(location.search).get("section") || undefined;
  const state = usePolicy(target, { repoID });
  const sourcesState = useLoad(() => api.get(repoPath(repoID, "/api/v1/sources")).then((r) => r.data), [repoID]);

  const deleteNotice = useNotice();
  const { busy: deleting, run: runDelete } = useAction(deleteNotice);
  const [confirmDelete, setConfirmDelete] = useState(false);
  // shown once a save leaves this policy with no snapshot schedule at all -- dismissible, since manual
  // scheduling is a legitimate choice too; the Sources page's own "no schedule" chip is the real backstop
  const [noScheduleWarning, setNoScheduleWarning] = useState(false);
  const sources = sourcesState.data?.sources?.map((r) => r.source) ?? [];
  const { owner, isSourceRoot } = sourceRelationship(target, sources);
  const hideSourceOnly = !isSourceRoot;

  const { repos: repoList } = useRepoNames();
  const base = [{ label: "Policies", to: "/policies" }];
  const trail = pathTrail(base, target, owner, isSourceRoot, repoID);
  const targetName = repoNameIn(repoList, repoID);

  const dirty = state.loaded && (state.dirty || (state.isNew && !state.saved));

  const onSave = () => {
    state.valid(); // throws, synchronously, with what's wrong
    return (
      state
        .save()
        // ask about what is now stored: the page's own preview (state.resolved) is delayed behind the typing,
        // so at this point it can be missing or describe an earlier draft
        .then(() => resolveEffectivePolicy(target, repoID).catch(() => null))
        .then((effective) => {
          if (effective && scheduleState(effective.scheduling) === "unscheduled") {
            setNoScheduleWarning(true);
          } else {
            navigate(-1);
          }
        })
    );
  };

  const doDelete = () => {
    deleteNotice.clear();
    runDelete(() => state.remove(), { fail: "Not deleted", then: () => navigate(-1) });
  };

  return (
    <Page
      title="Policy Edit"
      subtitle={
        <span className="nx-inline">
          <span>
            Source <Chip className="nx-path">{target.path}</Chip>
          </span>
          <span>
            Target <Chip>{targetName}</Chip>
          </span>
        </span>
      }
      trail={trail}
      crumb={`Policy Edit: ${target.path} on ${targetName}`}
      dirty={dirty}
      onSave={onSave}
      saveLabel="Save policy"
      actions={
        !state.isNew && (
          <Button variant="danger" disabled={deleting} onClick={() => setConfirmDelete(true)}>
            Delete policy
          </Button>
        )
      }
    >
      <NoticeBar notice={deleteNotice} />
      {!sourcesState.data && <Loading />}
      {sourcesState.data && (
        <PolicyTargetPicker
          target={target}
          sources={sources}
          onPick={(t) => navigate(policyEditorURL(t, undefined, repoID))}
        />
      )}
      {state.error && <Notice kind="error">{state.error}</Notice>}
      {!state.loaded && !state.error && <Loading />}
      {state.loaded && sourcesState.data && (
        <PolicyFields
          key={sourceQueryStringParams(target) + "#" + requestedSection}
          target={target}
          policyState={state}
          hideSourceOnly={hideSourceOnly}
          initialSection={requestedSection}
          rulesTarget={isSourceRoot ? { source: target.path, repoId: repoID } : undefined}
        />
      )}
      <CliCommand command={`policy set "${sourceString(target)}"`} />

      <ConfirmDialog
        show={confirmDelete}
        title="Delete this policy?"
        confirmLabel="Delete"
        danger
        busy={deleting}
        onCancel={() => setConfirmDelete(false)}
        onConfirm={doDelete}
      >
        Settings it defines fall back to the policies above it.
      </ConfirmDialog>

      <Dialog
        title="No snapshot schedule"
        footer={
          <>
            <Button variant="secondary" onClick={() => navigate(-1)}>
              Not now
            </Button>
            <Button
              variant="primary"
              onClick={() => {
                setNoScheduleWarning(false);
                navigate(policyEditorURL(target, "scheduling", repoID), { replace: true });
              }}
            >
              Set a schedule
            </Button>
          </>
        }
        show={noScheduleWarning}
        onClose={() => navigate(-1)}
      >
        This policy has no snapshot schedule configured -- nothing will back up automatically until one is set (a manual
        schedule is fine too, if that's the intent).
      </Dialog>
    </Page>
  );
}
