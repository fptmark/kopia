import React, { useEffect, useState } from "react";
import { formatCount } from "../format";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import InputGroup from "react-bootstrap/InputGroup";
import Spinner from "react-bootstrap/Spinner";
import { useNavigate } from "react-router";
import { api, errorMessage } from "../api";
import { useDebounced, useLoad } from "../hooks";
import { PolicyFields } from "../policy/PolicyFields";
import { usePolicy } from "../policy/usePolicy";
import { repoPath } from "../repository";
import { loadRepos, repoLabel } from "../repos";
import { createSource } from "../snapshots";
import { cancelTask, isRunning, loadTask } from "../tasks";
import { CliCommand, Field, Notice, Page, Panel, SizeText, Stat, Stats } from "../ui";

/** The result of an estimate: what a snapshot of the folder would hold, with the counts of what is left out. */
function Estimate({ taskId }) {
  const [task, setTask] = useState(null);

  useEffect(() => {
    let live = true;
    const tick = () =>
      loadTask(taskId).then((t) => {
        if (live) {
          setTask(t);
        }
        return t;
      });
    const timer = window.setInterval(
      () =>
        tick()
          .then((t) => t.endTime && window.clearInterval(timer))
          .catch(() => {}),
      500,
    );
    tick().catch(() => {});
    return () => {
      live = false;
      window.clearInterval(timer);
    };
  }, [taskId]);

  if (!task?.counters) {
    return <Spinner animation="border" size="sm" />;
  }
  const c = (k) => task.counters[k]?.value ?? 0;
  const running = isRunning(task);

  return (
    <Panel
      title={running ? "Estimating" : "Estimate"}
      data-testid="estimate-result"
      actions={
        running && (
          <Button size="sm" variant="secondary" onClick={() => cancelTask(task.id)}>
            Cancel
          </Button>
        )
      }
    >
      <Stats>
        <Stat
          label="Size"
          value={<SizeText bytes={c("Bytes")} />}
          note={
            <>
              <SizeText bytes={c("Excluded Bytes")} /> excluded
            </>
          }
        />
        <Stat label="Files" value={formatCount(c("Files"))} note={`${formatCount(c("Excluded Files"))} excluded`} />
        <Stat
          label="Folders"
          value={formatCount(c("Directories"))}
          note={`${formatCount(c("Excluded Directories"))} excluded`}
        />
        <Stat label="Errors" value={formatCount(c("Errors"))} note={`${formatCount(c("Ignored Errors"))} ignored`} />
      </Stats>
    </Panel>
  );
}

export function SnapshotCreate() {
  const navigate = useNavigate();
  const [path, setPath] = useState("");
  const typed = useDebounced(path, 300);
  const [source, setSource] = useState(null);
  const [estimate, setEstimate] = useState(null);
  const [message, setMessage] = useState(null);
  const [busy, setBusy] = useState(false);
  // Set true right before navigating away on success, so Page's unsaved-changes guard (which would
  // otherwise see a resolved path as still "dirty") doesn't ask to confirm leaving a page that just saved.
  const [submitted, setSubmitted] = useState(false);
  const repos = useLoad(loadRepos, []);
  // which repos to assign this source to -- defaults to the legacy/default repo only, so a single-repo
  // setup behaves exactly as before; the user opts in to additional repos explicitly.
  const [selectedRepoIds, setSelectedRepoIds] = useState(null);
  useEffect(() => {
    if (repos.data && selectedRepoIds === null) {
      setSelectedRepoIds(
        repos.data.some((r) => r.id === "default") ? ["default"] : repos.data.slice(0, 1).map((r) => r.id),
      );
    }
  }, [repos.data, selectedRepoIds]);
  const toggleRepo = (id) =>
    setSelectedRepoIds((sel) => (sel.includes(id) ? sel.filter((x) => x !== id) : [...sel, id]));

  // Path resolution and estimation are local-filesystem operations with no repo-specific answer, but their
  // routes still need SOME connected repo bound to the request -- the legacy/default one may not be
  // connected while another registered repo is (multi-repo Stage 6), so pick any repo that is.
  const connectedRepoId = (repos.data || []).find((r) => r.connected)?.id;

  // what the server makes of the typed path: the source it belongs to
  useEffect(() => {
    let live = true;
    if (!typed.trim()) {
      setSource(null);
      return undefined;
    }
    api
      .post(repoPath(connectedRepoId, "/api/v1/paths/resolve"), { path: typed })
      .then((r) => live && setSource(r.data.source))
      .catch(() => live && setSource(null));
    return () => {
      live = false;
    };
  }, [typed, connectedRepoId]);

  const target = source ?? { host: "", userName: "", path: "" };
  const policyState = usePolicy(target, { enabled: !!source?.path, repoID: connectedRepoId });

  const withPolicy = (action) => {
    try {
      return action(policyState.valid());
    } catch (e) {
      setMessage({ kind: "error", text: e.message });
      return undefined;
    }
  };

  const doEstimate = () =>
    withPolicy((policy) =>
      api
        .post(repoPath(connectedRepoId, "/api/v1/estimate"), {
          root: source.path,
          maxExamplesPerBucket: 10,
          policyOverride: policy,
        })
        .then((r) => setEstimate({ id: r.data.id, path: source.path }))
        .catch((e) => setMessage({ kind: "error", text: "Estimate not started: " + errorMessage(e) })),
    );

  const submit = (createSnapshot) =>
    withPolicy((policy) => {
      setBusy(true);
      setSubmitted(true);
      const targets = selectedRepoIds?.length ? selectedRepoIds : ["default"];
      return Promise.allSettled(
        targets.map((repoID) => createSource(repoID, { path: source.path, createSnapshot, policy })),
      ).then((results) => {
        const failed = results.filter((r) => r.status === "rejected");
        if (failed.length === 0) {
          navigate(-1);
          return;
        }
        setBusy(false);
        setSubmitted(false);
        const names = targets.filter((_, i) => results[i].status === "rejected");
        setMessage({
          kind: "error",
          text:
            failed.length === targets.length
              ? "Not started: " + errorMessage(failed[0].reason)
              : `Started in ${targets.length - failed.length} of ${targets.length} targets. Failed: ${names.join(", ")} (${errorMessage(failed[0].reason)})`,
        });
      });
    });

  const snapshotNow = () => submit(true);
  const onSave = () => submit(false);

  const ready = !!source?.path;
  const showRepoChecklist = (repos.data?.length ?? 0) > 1 && selectedRepoIds !== null;
  const targetsValid = !showRepoChecklist || selectedRepoIds.length > 0;
  const dirty = !submitted && !busy && ready && targetsValid;
  const saveDisabledReason = !ready ? "Enter a path first" : !targetsValid ? "Pick at least one target" : undefined;

  return (
    <Page
      title="New source"
      trail={[{ label: "Sources", to: "/snapshots" }]}
      dirty={dirty}
      onSave={onSave}
      saveDisabledReason={saveDisabledReason}
    >
      {message && (
        <Notice kind={message.kind} onClose={() => setMessage(null)}>
          {message.text}
        </Notice>
      )}
      <Panel title="Folder">
        <Field
          label="Path to back up"
          help={source?.path && source.path !== path.trim() ? `Resolved to ${source.path}` : undefined}
        >
          {(id) => (
            <InputGroup>
              <Form.Control
                id={id}
                autoFocus
                data-testid="control-path"
                placeholder="enter path to snapshot"
                value={path}
                onChange={(e) => setPath(e.target.value)}
              />
              {window.kopiaUI && (
                <Button variant="secondary" onClick={() => window.kopiaUI.selectDirectory(setPath)}>
                  Choose
                </Button>
              )}
            </InputGroup>
          )}
        </Field>
        <div className="nx-row">
          <Button variant="secondary" disabled={!ready} onClick={doEstimate} data-testid="estimate-now">
            Estimate
          </Button>
          <Button
            variant="primary"
            disabled={!ready || busy || !targetsValid}
            onClick={snapshotNow}
            data-testid="snapshot-now"
          >
            Snapshot now
          </Button>
        </div>
      </Panel>
      {ready && showRepoChecklist && (
        <Panel title="Targets">
          <Field label="Assign this source to">
            {() => (
              <div className="nx-stack">
                {repos.data.map((r) => (
                  <Form.Check
                    key={r.id}
                    id={"repo-" + r.id}
                    label={repoLabel(r)}
                    checked={selectedRepoIds.includes(r.id)}
                    onChange={() => toggleRepo(r.id)}
                    data-testid={"repo-check-" + r.id}
                  />
                ))}
              </div>
            )}
          </Field>
        </Panel>
      )}
      {estimate && estimate.path === source?.path && <Estimate taskId={estimate.id} />}
      {ready && policyState.loaded && (
        <>
          <h2 className="fs-5">Policy for this folder</h2>
          <PolicyFields target={target} policyState={policyState} />
        </>
      )}
      <CliCommand command={`snapshot create ${source?.path ?? path}`} />
    </Page>
  );
}
