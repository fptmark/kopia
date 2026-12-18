import React, { useCallback, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import { useLocation } from "react-router";
import { api, errorMessage } from "../api";
import { useLoad } from "../hooks";
import { cleanPolicy, setPath } from "../policy/helpers";
import { PolicyFields } from "../policy/PolicyFields";
import { loadRepos } from "../repos";
import { repoPath } from "../repository";
import { loadTemplate, propagateTemplate, saveTemplate } from "../templates";
import { ConfirmDialog, Loaded, Notice, Page, PathText } from "../ui";

const TITLES = { global: "Global template", source: "Source template", target: "Target template" };

const repoName = (repos, id) => repos?.find((r) => r.id === id)?.displayName || id;

function describe(level, key, repos) {
  const what =
    level === "global"
      ? "Applies to every source on every target."
      : level === "source"
        ? `Applies to ${key} on every target.`
        : `Applies to every source on ${repoName(repos, key)}.`;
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
            <PathText>{r.source}</PathText> on {repoName(repos, r.repoId)}:{" "}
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
  const [targets, setTargets] = useState(data.targets);
  const [busy, setBusy] = useState(false);
  const [results, setResults] = useState(null);
  const [error, setError] = useState("");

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
    setError("");
    setResults(null);
    loadTemplate(level, pathKey).then(
      (d) => {
        setTargets(d.targets);
        setConfirming(true);
      },
      (e) => setError(errorMessage(e)),
    );
  };

  const propagate = () => {
    setBusy(true);
    propagateTemplate(level, pathKey)
      .then(setResults, (e) => setError("Not propagated: " + errorMessage(e)))
      .finally(() => {
        setBusy(false);
        setConfirming(false);
      });
  };

  return (
    <Page
      title={TITLES[level]}
      subtitle={describe(level, pathKey, repos)}
      trail={[{ label: "Policies", to: "/policies" }, { label: TITLES[level] }]}
      dirty={dirty}
      onSave={onSave}
      onDiscard={discard}
      saveLabel="Save template"
      actions={
        <Button
          variant="secondary"
          disabled={dirty || busy}
          title={dirty ? "Save the template first" : undefined}
          onClick={ask}
          data-testid="propagate"
        >
          Propagate…
        </Button>
      }
    >
      {error && (
        <Notice kind="error" onClose={() => setError("")}>
          {error}
        </Notice>
      )}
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
            There is nothing to update: no source here was set up from templates. To set one up, open Sources, edit its
            targets and choose Generate from templates.
          </p>
        ) : (
          <>
            <p>This updates:</p>
            <ul>
              {targets.map((t) => (
                <li key={t.repoId + " " + t.source}>
                  <PathText>{t.source}</PathText> on {repoName(repos, t.repoId)}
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
