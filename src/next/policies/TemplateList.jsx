import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { Link, useNavigate } from "react-router";
import { useAction, useNotice } from "../hooks";
import { repoNameIn } from "../repos";
import { SetsBadges } from "../policy/SetsBadges";
import { rulesBucket, setSections } from "../policy/summary";
import {
  createTemplate,
  deleteTemplate,
  LEVEL_LABEL,
  LEVELS,
  sameTemplate,
  templateName,
  templateURL,
} from "../templates";
import { ConfirmDialog, DataTable, Dialog, Field, Muted, NoticeBar, PathText, Select, StatusBadge } from "../ui";

const LEVEL_KIND = { global: "neutral", source: "info", target: "ok" };

/** Every template -- Global, one per source, one per target -- with what it sets, and how many policies use it. */
export function TemplateList({ data, reload }) {
  const { templates, repos, rules, pairs } = data;
  const [deleting, setDeleting] = useState(null);
  const notice = useNotice();
  const { busy, run } = useAction(notice);

  const usedBy = (t) => pairs.filter((p) => p.templates.some((x) => sameTemplate(x, t)));

  const remove = () =>
    run(() => deleteTemplate(deleting.level, deleting.key), {
      ok: `Deleted the ${LEVEL_LABEL[deleting.level]} template ${templateName(deleting, repos)}.`,
      fail: "Not deleted",
      then: reload,
    }).then(() => setDeleting(null));

  const columns = [
    {
      id: "level",
      header: "Level",
      width: "7rem",
      accessor: (t) => LEVELS.indexOf(t.level),
      cell: (t) => <StatusBadge kind={LEVEL_KIND[t.level]}>{LEVEL_LABEL[t.level]}</StatusBadge>,
    },
    {
      id: "name",
      header: "Template",
      accessor: (t) => templateName(t, repos),
      cell: (t) => (
        <Link
          to={templateURL(t.level, t.key)}
          className={t.level === "source" ? "nx-path" : undefined}
          data-testid="template-link"
        >
          {t.level === "global" ? "Global (every source on every target)" : templateName(t, repos)}
        </Link>
      ),
    },
    {
      id: "sets",
      header: "Sets",
      cell: (t) => (
        <SetsBadges
          sections={setSections(
            t.policy,
            rules,
            rulesBucket(
              t.level === "global"
                ? { level: "global" }
                : t.level === "source"
                  ? { level: "source", source: t.key }
                  : { level: "target", repoId: t.key },
            ),
          )}
          editorURL={(id) => templateURL(t.level, t.key, id)}
        />
      ),
    },
    {
      id: "used",
      header: "Used by",
      width: "8rem",
      accessor: (t) => usedBy(t).length,
      cell: (t) => {
        const n = usedBy(t).length;
        return n === 0 ? <Muted>no policies</Muted> : `${n} polic${n === 1 ? "y" : "ies"}`;
      },
    },
    {
      id: "actions",
      header: "",
      align: "end",
      interactive: true,
      cell: (t) => (
        <div className="nx-inline">
          <Button as={Link} size="sm" variant="secondary" to={templateURL(t.level, t.key)}>
            Edit
          </Button>
          <Button
            size="sm"
            variant="secondary"
            disabled={t.level === "global" || busy}
            title={t.level === "global" ? "The Global template cannot be deleted" : undefined}
            onClick={() => setDeleting(t)}
            data-testid={"delete-template-" + t.level}
          >
            Delete
          </Button>
        </div>
      ),
    },
  ];

  const using = deleting ? usedBy(deleting) : [];

  return (
    <>
      <NoticeBar notice={notice} />
      <DataTable
        label="templates"
        data={templates}
        columns={columns}
        getRowId={(t) => t.level + ":" + t.key}
        paged={false}
        initialSort={{ id: "level", desc: false }}
        emptyText="No templates."
      />
      <ConfirmDialog
        show={!!deleting}
        title="Delete this template?"
        confirmLabel="Delete"
        danger
        busy={busy}
        onCancel={() => setDeleting(null)}
        onConfirm={remove}
      >
        {deleting && (
          <>
            <p>
              The {LEVEL_LABEL[deleting.level]} template <strong>{templateName(deleting, repos)}</strong>, its settings
              and its rules are deleted.
            </p>
            {using.length === 0 ? (
              <p>No policy uses it.</p>
            ) : (
              <>
                <p>
                  It is taken off these policies, which lose the rules and settings it wrote (anything set by hand
                  stays):
                </p>
                <ul>
                  {using.map((p) => (
                    <li key={p.source.path + " " + p.repoId}>
                      <PathText>{p.source.path}</PathText> on {repoNameIn(repos, p.repoId)}
                    </li>
                  ))}
                </ul>
              </>
            )}
          </>
        )}
      </ConfirmDialog>
    </>
  );
}

/** Creates an empty Source or Target template, then opens it. Only a source or target without one is offered. */
export function NewTemplateDialog({ data, onClose }) {
  const { templates, repos, sources } = data;
  const navigate = useNavigate();
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const free = {
    source: sources
      .map((s) => s.source.path)
      .filter((k) => !templates.some((t) => sameTemplate(t, { level: "source", key: k }))),
    target: repos.map((r) => r.id).filter((k) => !templates.some((t) => sameTemplate(t, { level: "target", key: k }))),
  };
  const [level, setLevel] = useState(free.source.length || !free.target.length ? "source" : "target");
  const [key, setKey] = useState("");
  const options = free[level];
  const chosen = options.includes(key) ? key : (options[0] ?? "");

  return (
    <Dialog
      title="New template"
      onClose={() => !busy && onClose()}
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={busy || !chosen}
            data-testid="confirm"
            onClick={() =>
              run(() => createTemplate(level, chosen), {
                fail: "Not created",
                then: () => navigate(templateURL(level, chosen)),
              })
            }
          >
            Create
          </Button>
        </>
      }
    >
      <NoticeBar notice={notice} />
      <Field label="Level">
        {(id) => (
          <Select id={id} value={level} onChange={(v) => setLevel(v)}>
            <option value="source">Source: settings for one source on every target</option>
            <option value="target">Target: settings for every source on one target</option>
          </Select>
        )}
      </Field>
      {options.length === 0 ? (
        <p className="nx-muted">Every {level} already has a template.</p>
      ) : (
        <Field label={level === "source" ? "Source" : "Target"}>
          {(id) => (
            <Select id={id} value={chosen} onChange={(v) => setKey(v)}>
              {options.map((k) => (
                <option key={k} value={k}>
                  {level === "source" ? k : repoNameIn(repos, k)}
                </option>
              ))}
            </Select>
          )}
        </Field>
      )}
    </Dialog>
  );
}
