import React, { useEffect, useState } from "react";
import Button from "react-bootstrap/Button";
import InputGroup from "react-bootstrap/InputGroup";
import { useNavigate } from "react-router";
import { api } from "../api";
import { useAction, useDebounced, useLoad, useNotice } from "../hooks";
import { applyTemplateChoices, EditAfter, TemplateChoices } from "../policy/TemplateChoices";
import { repoPath } from "../repository";
import { loadRepos } from "../repos";
import { rememberSource } from "../snapshots";
import { listTemplates, templateURL } from "../templates";
import { Dialog, Field, Loaded, NoticeBar, TextInput } from "../ui";
import { DirectoryBrowseButton } from "../ui/DirectoryBrowser";
import { Estimate } from "./Estimate";

/**
 * Adds a folder as a source: the folder, its Source template (blank, copied from another source's, or none), and
 * an estimate of what a snapshot of it would hold. It has no target yet; onAdded gets the source's path so the
 * caller can open its Targets list to add one.
 */
export function AddSourceDialog({ onClose, onAdded }) {
  const navigate = useNavigate();
  const [path, setPath] = useState("");
  const typed = useDebounced(path, 300);
  const [source, setSource] = useState(null);
  const [estimate, setEstimate] = useState(null);
  const [choices, setChoices] = useState({});
  const [editAfter, setEditAfter] = useState(false);
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const repos = useLoad(loadRepos, []);
  const templates = useLoad(listTemplates, []);

  // Resolving a path and estimating it are local-filesystem questions with no repo-specific answer, but the
  // routes still need some connected repo to bind to.
  const connectedRepoId = (repos.data || []).find((r) => r.connected)?.id;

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

  const ready = !!source?.path;
  const candidates = ready ? [{ level: "source", key: source.path }] : [];
  const usesTemplate = candidates.length > 0 && (choices["source:" + source.path]?.use ?? true);

  const doEstimate = () =>
    run(
      () => api.post(repoPath(connectedRepoId, "/api/v1/estimate"), { root: source.path, maxExamplesPerBucket: 10 }),
      {
        fail: "Estimate not started",
        then: (r) => setEstimate({ id: r.data.id, path: source.path }),
      },
    );

  const add = () =>
    run(
      async () => {
        await rememberSource(connectedRepoId, source.path);
        await applyTemplateChoices(candidates, templates.data, choices);
      },
      {
        fail: "Not added",
        then: () => {
          if (editAfter && usesTemplate) {
            navigate(templateURL("source", source.path));
          } else {
            onAdded(source.path);
          }
        },
      },
    );

  return (
    <Dialog
      title="Add source"
      size="lg"
      onClose={() => !busy && onClose()}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={busy || !ready || !templates.data} data-testid="add-source" onClick={add}>
            Add
          </Button>
        </>
      }
    >
      <NoticeBar notice={notice} />
      <Field
        label="Path to back up"
        help={source?.path && source.path !== path.trim() ? `Resolved to ${source.path}` : undefined}
      >
        {(id) => (
          <InputGroup>
            <TextInput
              id={id}
              autoFocus
              data-testid="control-path"
              placeholder="enter path to snapshot"
              value={path}
              onChange={(v) => setPath(v)}
            />
            {window.kopiaUI ? (
              <Button variant="secondary" onClick={() => window.kopiaUI.selectDirectory(setPath)}>
                Choose
              </Button>
            ) : (
              <DirectoryBrowseButton path={path} onSelect={setPath} />
            )}
          </InputGroup>
        )}
      </Field>
      <div className="nx-row">
        <Button variant="secondary" disabled={!ready || busy} onClick={doEstimate} data-testid="estimate-now">
          Estimate
        </Button>
      </div>
      {estimate && estimate.path === source?.path && <Estimate taskId={estimate.id} />}
      {ready && (
        <Loaded state={templates}>
          {(existing) => (
            <>
              <h3 className="fs-6">Source template</h3>
              <TemplateChoices
                candidates={candidates}
                existing={existing}
                repos={repos.data ?? []}
                value={choices}
                onChange={setChoices}
              />
              <EditAfter
                what="template"
                checked={editAfter && usesTemplate}
                disabled={!usesTemplate}
                onChange={setEditAfter}
              />
            </>
          )}
        </Loaded>
      )}
    </Dialog>
  );
}
