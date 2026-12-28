import React, { useCallback, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import { useLocation, useNavigate } from "react-router";
import { api } from "../api";
import { useAction, useLoad, useNotice } from "../hooks";
import { cleanPolicy, setPath } from "../policy/helpers";
import { PolicyFields } from "../policy/PolicyFields";
import { loadRepos, repoNameIn } from "../repos";
import { repoPath } from "../repository";
import { deleteTemplate, loadTemplate, saveTemplate } from "../templates";
import { ConfirmDialog, Loaded, NoticeBar, Page } from "../ui";

const TITLES = { global: "Global template", source: "Source template", target: "Target template" };

function describe(level, key, repos) {
  const what =
    level === "global"
      ? "Applies to every source on every target."
      : level === "source"
        ? `Applies to ${key} on every target.`
        : `Applies to every source on ${repoNameIn(repos, key)}.`;
  return what + " A target template beats a source template, which beats the global one. Changes apply at once.";
}

function Editor({ level, pathKey, data, repos, algorithms, section }) {
  const [policy, setPolicy] = useState(data.policy);
  const [original, setOriginal] = useState(() => JSON.stringify(cleanPolicy(data.policy)));
  // the schedule controls read their mode once, so discarding has to remount them
  const [version, setVersion] = useState(0);
  const [deleting, setDeleting] = useState(false);
  const navigate = useNavigate();
  const targets = data.targets;
  const notice = useNotice();
  const { busy, run } = useAction(notice);

  const draft = useMemo(() => {
    try {
      return JSON.stringify(cleanPolicy(policy));
    } catch {
      return null; // a time of day that is still being typed
    }
  }, [policy]);
  const dirty = draft === null || draft !== original;
  const change = useCallback((path, value) => setPolicy((p) => setPath(p, path, value)), []);

  const onSave = () => {
    const sent = cleanPolicy(policy); // throws, synchronously, with what's wrong
    return saveTemplate(level, pathKey, sent).then(() => {
      setOriginal(JSON.stringify(sent));
    });
  };

  const discard = () => {
    setPolicy(JSON.parse(original));
    setVersion((v) => v + 1);
  };

  const remove = () =>
    run(() => deleteTemplate(level, pathKey), { fail: "Not deleted", then: () => navigate("/policies") });

  return (
    <Page
      title={TITLES[level]}
      subtitle={describe(level, pathKey, repos)}
      trail={[{ label: "Policies", to: "/policies" }, { label: TITLES[level] }]}
      crumb={
        level === "global"
          ? TITLES[level]
          : `${TITLES[level]}: ${level === "source" ? pathKey : repoNameIn(repos, pathKey)}`
      }
      dirty={dirty}
      onSave={onSave}
      onDiscard={discard}
      saveLabel="Save template"
      actions={
        <>
          <Button
            variant="danger"
            disabled={level === "global" || busy}
            title={level === "global" ? "The Global template cannot be deleted" : undefined}
            onClick={() => setDeleting(true)}
            data-testid="delete-template"
          >
            Delete template
          </Button>
        </>
      }
    >
      <NoticeBar notice={notice} />
      <PolicyFields
        key={version}
        initialSection={section}
        target={{ host: "", userName: "", path: level === "source" ? pathKey : "" }}
        policyState={{ policy, change, resolved: null, algorithms }}
        template={{
          level,
          source: level === "source" ? pathKey : "",
          repoId: level === "target" ? pathKey : "",
        }}
      />

      <ConfirmDialog
        show={deleting}
        title="Delete this template?"
        confirmLabel="Delete"
        danger
        busy={busy}
        onCancel={() => setDeleting(false)}
        onConfirm={remove}
      >
        <p>
          This template, its settings and its rules are deleted.{" "}
          {targets.length === 0
            ? "No policy uses it."
            : `It is taken off the ${targets.length} polic${targets.length === 1 ? "y" : "ies"} using it, which stop following it.`}
        </p>
      </ConfirmDialog>
    </Page>
  );
}

/** Edits one policy template: its settings (saved together) and its Backup Rules (saved as made). */
export function PolicyTemplate() {
  const q = new URLSearchParams(useLocation().search);
  const level = TITLES[q.get("level")] ? q.get("level") : "global";
  const pathKey = level === "global" ? "" : (q.get("key") ?? "");

  const state = useLoad(
    () =>
      Promise.all([
        loadTemplate(level, pathKey),
        loadRepos(),
        api.get(repoPath(level === "target" ? pathKey : undefined, "/api/v1/repo/algorithms")).then((r) => r.data),
      ]).then(([data, repos, algorithms]) => ({ data, repos, algorithms })),
    [level, pathKey],
  );

  return (
    <Loaded state={state}>
      {({ data, repos, algorithms }) => (
        <Editor
          key={level + " " + pathKey}
          level={level}
          pathKey={pathKey}
          data={data}
          repos={repos}
          algorithms={algorithms}
          section={q.get("section") || undefined}
        />
      )}
    </Loaded>
  );
}
