import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { Link, useNavigate } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { useAction, useNotice } from "../hooks";
import { repoNameIn } from "../repos";
import { PropagatePairDialog, pairChangeText } from "../policy/PairTemplates";
import { TemplateChips } from "../policy/TemplateChips";
import { createSource } from "../snapshots";
import { hasTemplate, pairCandidates, sameTemplate, setPairTemplates, templateId } from "../templates";
import { Check, DataTable, Dialog, Field, Muted, NoticeBar, Select } from "../ui";
import { templateExists } from "./overview";

/** Every source on a target -- its policy -- with the templates it uses. */
export function PairList({ data, reload }) {
  const { repos, pairs } = data;
  const [propagating, setPropagating] = useState(null);

  const columns = [
    {
      id: "source",
      header: "Source",
      accessor: (p) => p.source.path,
      cell: (p) => (
        <Link to={policyEditorURL(p.source, "templates", p.repoId)} className="nx-path" data-testid="pair-link">
          {p.source.path}
        </Link>
      ),
    },
    { id: "target", header: "Target", accessor: (p) => repoNameIn(repos, p.repoId) },
    {
      id: "templates",
      header: "Templates",
      cell: (p) => <TemplateChips templates={p.templates} repos={repos} />,
    },
    {
      id: "actions",
      header: "",
      align: "end",
      interactive: true,
      cell: (p) => (
        <div className="nx-inline">
          <Button as={Link} size="sm" variant="secondary" to={policyEditorURL(p.source, undefined, p.repoId)}>
            Edit
          </Button>
          <Button
            size="sm"
            variant="secondary"
            disabled={p.templates.length === 0}
            title={p.templates.length === 0 ? "This policy uses no templates" : undefined}
            onClick={() => setPropagating(p)}
          >
            Propagate…
          </Button>
        </div>
      ),
    },
  ];

  return (
    <>
      <DataTable
        label="source and target policies"
        data={pairs}
        columns={columns}
        getRowId={(p) => p.source.path + " " + p.repoId}
        initialSort={{ id: "source", desc: false }}
        emptyText="No source is assigned to a target yet."
      />
      {propagating && (
        <PropagatePairDialog
          source={propagating.source.path}
          repoId={propagating.repoId}
          applied={propagating.templates}
          repos={repos}
          onClose={() => setPropagating(null)}
          onDone={() => {
            setPropagating(null);
            reload();
          }}
        />
      )}
    </>
  );
}

/**
 * Creates the policy of a source on a target: pick both, and which templates it starts from. A source not yet
 * assigned to that target is assigned (without taking a snapshot). The templates can be changed later.
 */
export function NewPairDialog({ data, onClose }) {
  const { templates, repos, sources } = data;
  const navigate = useNavigate();
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const [path, setPath] = useState(sources[0]?.source.path ?? "");
  const [repoId, setRepoId] = useState(repos[0]?.id ?? "");
  const [unticked, setUnticked] = useState([]);

  const entry = sources.find((s) => s.source.path === path);
  const candidates = path && repoId ? pairCandidates(path, repoId).filter((t) => templateExists(templates, t)) : [];
  const picked = candidates.filter((t) => !hasTemplate(unticked, t));
  const assigned = entry?.repos?.some((r) => r.repoId === repoId);

  const create = () =>
    run(
      async () => {
        if (!assigned) {
          await createSource(repoId, { path, createSnapshot: false, policy: {} });
        }
        return setPairTemplates(path, repoId, picked);
      },
      {
        ok: (r) => (picked.length ? "Created. " + pairChangeText(r) : "Created."),
        fail: "Not created",
        then: () => navigate(policyEditorURL(entry.source, "templates", repoId)),
      },
    );

  return (
    <Dialog
      title="New source and target policy"
      onClose={() => !busy && onClose()}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={busy || !entry || !repoId} data-testid="confirm" onClick={create}>
            Create
          </Button>
        </>
      }
    >
      <NoticeBar notice={notice} />
      {sources.length === 0 ? (
        <p className="nx-muted">There are no sources yet. Add one on the Sources page first.</p>
      ) : (
        <>
          <Field label="Source">
            {(id) => (
              <Select id={id} value={path} onChange={(v) => setPath(v)}>
                {sources.map((s) => (
                  <option key={s.source.path} value={s.source.path}>
                    {s.source.path}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Field label="Target">
            {(id) => (
              <Select id={id} value={repoId} onChange={(v) => setRepoId(v)}>
                {repos.map((r) => (
                  <option key={r.id} value={r.id}>
                    {repoNameIn(repos, r.id)}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Field label="Start from these templates">
            {() => (
              <div className="nx-stack">
                {candidates.map((t) => (
                  <Check
                    key={templateId(t)}
                    id={"new-pair-" + templateId(t)}
                    label={
                      t.level === "global"
                        ? "Global"
                        : t.level === "source"
                          ? "Source " + t.key
                          : "Target " + repoNameIn(repos, t.key)
                    }
                    checked={!hasTemplate(unticked, t)}
                    onChange={() =>
                      setUnticked((u) => (hasTemplate(u, t) ? u.filter((x) => !sameTemplate(x, t)) : [...u, t]))
                    }
                  />
                ))}
                {candidates.length < 3 && (
                  <Muted>A Source or Target template that does not exist yet can be created from the list above.</Muted>
                )}
              </div>
            )}
          </Field>
          {!assigned && entry && (
            <Muted>This source is not on that target yet; creating the policy adds it there.</Muted>
          )}
        </>
      )}
    </Dialog>
  );
}
