import React, { useCallback, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import { useLocation, useNavigate } from "react-router";
import { api } from "../api";
import { useAction, useLoad, useNotice } from "../hooks";
import { cleanPolicy, setPath } from "../policy/helpers";
import { PolicyFields } from "../policy/PolicyFields";
import { loadRepos, repoNameIn } from "../repos";
import { repoPath } from "../repository";
import { deleteTemplate, loadTemplate, propagateTemplate, saveTemplate } from "../templates";
import { ConfirmDialog, Loaded, Notice, NoticeBar, Page, PathText } from "../ui";

const TITLES = { global: "Global template", source: "Source template", target: "Target template" };

function describe(level, key, repos) {
  const what =
    level === "global"
      ? "Applies to every source on every target."
      : level === "source"
        ? `Applies to ${key} on every target.`
        : `Applies to every source on ${repoNameIn(repos, key)}.`;
  return what + " A target template beats a source template, which beats the global one.";
}

/** One line per pair a propagate touched: what changed there, or why it could not. */
function Results({ results, repos, onClose }) {
  const failed = results.some((r) => r.rulesError || r.policyError);
  return (
    <Notice kind={failed ? "error" : "success"} onClose={onClose}>
      <div data-testid="propagate-results">
        {results.length === 0 && "Nothing to update."}
        {results.map((r) => (
          <div key={r.repoId + " " + r.source}>
            <PathText>{r.source}</PathText> on {repoNameIn(repos, r.repoId)}:{" "}
            {r.rulesError || r.policyError
              ? "failed -- " + [...new Set([r.rulesError, r.policyError].filter(Boolean))].join("; ")
              : "updated"}
          </div>
        ))}
      </div>
    </Notice>
  );
}

function Editor({ level, pathKey, data, repos, algorithms, section }) {
  const [policy, setPolicy] = useState(data.policy);
  const [original, setOriginal] = useState(() => JSON.stringify(cleanPolicy(data.policy)));
  // the schedule controls read their mode once, so discarding has to remount them
  const [version, setVersion] = useState(0);
  const [confirming, setConfirming] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const navigate = useNavigate();
  const [targets, setTargets] = useState(data.targets);
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const [results, setResults] = useState(null);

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
    setResults(null);
    return saveTemplate(level, pathKey, sent).then(() => {
      setOriginal(JSON.stringify(sent));
    });
  };

  const discard = () => {
    setPolicy(JSON.parse(original));
    setVersion((v) => v + 1);
  };

  // ask again which pairs there are: one may have been added or removed since the page opened
  const ask = () => {
    notice.clear();
    setResults(null);
    run(() => loadTemplate(level, pathKey), {
      fail: "",
      then: (d) => {
        setTargets(d.targets);
        setConfirming(true);
      },
    });
  };

  const propagate = () => {
    run(() => propagateTemplate(level, pathKey), { fail: "Not propagated", then: setResults }).then(() =>
      setConfirming(false),
    );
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
            variant="secondary"
            disabled={dirty || busy}
            title={dirty ? "Save the template first" : undefined}
            onClick={ask}
            data-testid="propagate"
          >
            Propagate…
          </Button>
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
      {results && <Results results={results} repos={repos} onClose={() => setResults(null)} />}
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
            : `It is taken off the ${targets.length} polic${targets.length === 1 ? "y" : "ies"} using it, which lose the rules and settings it wrote (anything set by hand stays).`}
        </p>
      </ConfirmDialog>

      <ConfirmDialog
        show={confirming}
        title="Propagate this template?"
        confirmLabel="Propagate"
        busy={busy}
        disabled={targets.length === 0}
        onCancel={() => setConfirming(false)}
        onConfirm={propagate}
      >
        {targets.length === 0 ? (
          <p>
            There is nothing to update: no policy uses this template yet. Add it to one under Policies, in that policy's
            Templates tab.
          </p>
        ) : (
          <>
            <p>This re-applies the template to these policies:</p>
            <ul>
              {targets.map((t) => (
                <li key={t.repoId + " " + t.source}>
                  <PathText>{t.source}</PathText> on {repoNameIn(repos, t.repoId)}
                </li>
              ))}
            </ul>
            <p>
              Every setting this template sets is overwritten there, including ones changed by hand. Rules added by hand
              are kept.
            </p>
          </>
        )}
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
