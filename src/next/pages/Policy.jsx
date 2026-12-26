import React, { useCallback, useEffect, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import { useLocation, useNavigate } from "react-router";
import { policyEditorURL, PolicyTypeName, sourceQueryStringParams } from "../../utils/policyutil";
import { api } from "../api";
import { useAction, useLoad, useNotice } from "../hooks";
import { cleanPolicy, setPath } from "../policy/helpers";
import { PolicyFields } from "../policy/PolicyFields";
import { PolicyTargetPicker, sourceRelationship } from "../policy/PolicyTargetPicker";
import { usePolicy } from "../policy/usePolicy";
import { resolveEffectivePolicy, scheduleState } from "../policy/scheduleState";
import { repoNameIn, useRepoNames } from "../repos";
import { repoPath } from "../repository";
import { loadAllSources, sourceString } from "../snapshots";
import { Chip, CliCommand, ConfirmDialog, Dialog, Loading, Notice, NoticeBar, Page } from "../ui";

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
 * The settings of one policy: what it says, and what ends up in effect for it. Reached either with a real
 * target (from the Policies list, or from this page's own "Policy for" source picker) or with none at all (the
 * "Add a policy" button) -- which still shows every tab, just against a draft with nothing to resolve yet, so
 * picking a source below is the only thing Save is waiting on.
 */
export function Policy() {
  const location = useLocation();
  const navigate = useNavigate();
  const target = targetFromSearch(location.search);
  const requestedSection = new URLSearchParams(location.search).get("section") || undefined;
  // Which repo this policy belongs to -- unambiguous for a single-repo setup (undefined, unscoped), but a
  // source assigned to several repos needs it: the merged Sources page's per-repo sub-row always links
  // here with it (policyEditorURL's third argument).
  const repoID = new URLSearchParams(location.search).get("repo") || undefined;
  // No query string at all (as opposed to one with every part empty, which is the global policy on purpose):
  // no source picked yet.
  const isNewPick = location.search === "";
  const state = usePolicy(target, { enabled: !isNewPick, repoID });
  const sourcesState = useLoad(() => api.get(repoPath(repoID, "/api/v1/sources")).then((r) => r.data), [repoID]);
  const algorithmsState = useLoad(
    () => api.get(repoPath(repoID, "/api/v1/repo/algorithms")).then((r) => r.data),
    [repoID],
    {
      enabled: isNewPick,
    },
  );

  const [draftPolicy, setDraftPolicy] = useState({});
  const draftChange = useCallback((path, value) => setDraftPolicy((p) => setPath(p, path, value)), []);
  const draftDirty = useMemo(() => {
    try {
      return Object.keys(cleanPolicy(draftPolicy)).length > 0;
    } catch {
      return true; // a time of day still being typed counts as a change
    }
  }, [draftPolicy]);

  const deleteNotice = useNotice();
  const { busy: deleting, run: runDelete } = useAction(deleteNotice);
  const [confirmDelete, setConfirmDelete] = useState(false);
  // picked from the blank "Add policy" start, but it turned out this source already has one
  const [switchedToExisting, setSwitchedToExisting] = useState(false);
  // shown once a save leaves this policy with no snapshot schedule at all -- dismissible, since manual
  // scheduling is a legitimate choice too; the Sources page's own "no schedule" chip is the real backstop
  const [noScheduleWarning, setNoScheduleWarning] = useState(false);
  useEffect(() => {
    if (location.state?.fromAdd && state.loaded && !state.isNew) {
      setSwitchedToExisting(true);
    }
  }, [location.state, state.loaded, state.isNew]);
  const isGlobal = !isNewPick && !target.host && !target.userName && !target.path;
  const sources = sourcesState.data?.sources?.map((r) => r.source) ?? [];
  const { owner, isSourceRoot } = sourceRelationship(target, sources);
  const hideSourceOnly = !!target.path && !isSourceRoot;

  // The Policies list links here with no ?repo= at all (it's not repo-specific); the Rules tab still needs
  // one concrete target to show, so fall back to the source's sole assigned repo when there's exactly one --
  // an explicit ?repo= (from the Sources page's own per-repo row) always wins when present.
  const allSourcesState = useLoad(loadAllSources, [], { enabled: isSourceRoot && !repoID });
  const assigned = allSourcesState.data?.sources?.find((s) => s.source.path === target.path)?.repos;
  // with no ?repo= the page shows the default target's policy, so that target's rules belong beside it
  const rulesRepoID =
    repoID ||
    assigned?.find((r) => r.repoId === "default")?.repoId ||
    (assigned?.length === 1 ? assigned[0].repoId : undefined);

  const { repos: repoList } = useRepoNames();
  const base = [{ label: "Policies", to: "/policies" }];
  const trail = isNewPick
    ? [...base, { label: "New policy" }]
    : target.path
      ? pathTrail(base, target, owner, isSourceRoot, repoID)
      : base;

  // dirty stays false while there is no target to save against yet -- the "Add policy" draft before a source
  // is picked has nothing Page can save, and saveDisabledReason explains the disabled button instead.
  const dirty = !isNewPick && state.loaded && (state.dirty || (state.isNew && !state.saved));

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
      title={isNewPick ? "New policy" : "Policy Edit"}
      subtitle={
        !isNewPick &&
        (target.path ? (
          <span className="nx-inline">
            <span>
              Source <Chip className="nx-path">{target.path}</Chip>
            </span>
            <span>
              Target <Chip>{repoNameIn(repoList, rulesRepoID || "default")}</Chip>
            </span>
          </span>
        ) : (
          PolicyTypeName(target)
        ))
      }
      trail={trail}
      crumb={
        isNewPick
          ? "New policy"
          : target.path
            ? `Policy Edit: ${target.path} on ${repoNameIn(repoList, rulesRepoID || "default")}`
            : `Policy Edit: ${PolicyTypeName(target)}`
      }
      dirty={dirty}
      onSave={onSave}
      saveLabel="Save policy"
      saveDisabledReason={isNewPick ? "Pick a source below first" : undefined}
      actions={
        !isNewPick &&
        !state.isNew && (
          <Button
            variant="danger"
            disabled={isGlobal || deleting}
            onClick={() => setConfirmDelete(true)}
            title={isGlobal ? "The global policy cannot be deleted" : undefined}
          >
            Delete policy
          </Button>
        )
      }
    >
      <NoticeBar notice={deleteNotice} />
      {(isNewPick || target.path) && !sourcesState.data && <Loading />}
      {(isNewPick || target.path) && sourcesState.data && (
        <PolicyTargetPicker
          target={target}
          sources={sources}
          showCombo={isNewPick}
          onPick={(t) =>
            navigate(policyEditorURL(t, undefined, repoID), isNewPick ? { state: { fromAdd: true } } : undefined)
          }
        />
      )}
      {!isNewPick && state.error && <Notice kind="error">{state.error}</Notice>}
      {!isNewPick && !state.loaded && !state.error && <Loading />}
      {isNewPick && (
        <PolicyFields
          target={target}
          policyState={{
            policy: draftPolicy,
            change: draftChange,
            resolved: null,
            algorithms: algorithmsState.data,
            loaded: true,
            isNew: true,
            dirty: draftDirty,
          }}
          initialSection={requestedSection}
        />
      )}
      {!isNewPick && state.loaded && (!target.path || sourcesState.data) && (
        <>
          <PolicyFields
            key={sourceQueryStringParams(target) + "#" + requestedSection}
            target={target}
            policyState={state}
            hideSourceOnly={hideSourceOnly}
            initialSection={requestedSection}
            rulesTarget={isSourceRoot && rulesRepoID ? { source: target.path, repoId: rulesRepoID } : undefined}
          />
        </>
      )}
      {!isNewPick && <CliCommand command={`policy set "${sourceString(target)}"`} />}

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

      <Dialog
        title="Switching to edit mode"
        footer={
          <>
            <Button variant="primary" onClick={() => setSwitchedToExisting(false)}>
              Got it
            </Button>
          </>
        }
        show={switchedToExisting}
        onClose={() => setSwitchedToExisting(false)}
      >
        Policy exists for this source — switching to edit mode.
      </Dialog>
    </Page>
  );
}
