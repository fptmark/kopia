import React from "react";
import Button from "react-bootstrap/Button";
import { Link } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { useAction, useNotice } from "../hooks";
import { repoNameIn } from "../repos";
import { hasTemplate, LEVEL_LABEL, pairCandidates, sameTemplate, setPairTemplates, templateExists } from "../templates";
import { Check, Chip, DataTable, Muted, NoticeBar, SourceChip } from "../ui";

/**
 * One template of one active policy: a tick that makes it follow that template, live. Global has no tick: it always
 * applies.
 */
function TemplateCell({ pair, template, templates, busy, onInclude }) {
  if (template.level === "global") {
    return <Muted>always</Muted>;
  }
  if (!templateExists(templates, template)) {
    return <Muted title={`No ${LEVEL_LABEL[template.level]} template yet`}>–</Muted>;
  }
  const included = hasTemplate(pair.templates, template);
  const name = LEVEL_LABEL[template.level];
  return (
    <div className="nx-inline nx-cell-template">
      <Check
        id={`include-${pair.source.path}-${pair.repoId}-${template.level}`}
        label=""
        aria-label={`Include ${name}`}
        checked={included}
        disabled={busy}
        onChange={() => onInclude(pair, template, !included)}
      />
    </div>
  );
}

/** Every source on a target -- its active policy -- with the templates it follows. */
export function PairList({ data, reload }) {
  const { repos, pairs, templates } = data;
  const notice = useNotice();
  const { busy, run } = useAction(notice);

  const include = (p, t, on) =>
    run(
      () =>
        setPairTemplates(
          p.source.path,
          p.repoId,
          on ? [...p.templates, t] : p.templates.filter((x) => !sameTemplate(x, t)),
        ),
      { fail: "Not changed", then: reload },
    );

  const templateColumn = (level) => ({
    id: "template-" + level,
    header: LEVEL_LABEL[level],
    align: "center",
    interactive: true,
    cell: (p) => (
      <TemplateCell
        pair={p}
        template={pairCandidates(p.source.path, p.repoId).find((t) => t.level === level)}
        templates={templates}
        busy={busy}
        onInclude={include}
      />
    ),
  });

  const columns = [
    {
      id: "source",
      header: "Source",
      accessor: (p) => p.source.path,
      cell: (p) => <SourceChip source={p.source} />,
    },
    {
      id: "target",
      header: "Target",
      accessor: (p) => repoNameIn(repos, p.repoId),
      cell: (p) => <Chip>{repoNameIn(repos, p.repoId)}</Chip>,
    },
    templateColumn("global"),
    templateColumn("source"),
    templateColumn("target"),
    {
      id: "actions",
      header: "",
      align: "end",
      interactive: true,
      cell: (p) => (
        <Button as={Link} size="sm" variant="secondary" to={policyEditorURL(p.source, undefined, p.repoId)}>
          Edit
        </Button>
      ),
    },
  ];

  return (
    <>
      <NoticeBar notice={notice} />
      <DataTable
        label="active policies"
        data={pairs}
        columns={columns}
        getRowId={(p) => p.source.path + " " + p.repoId}
        initialSort={{ id: "source", desc: false }}
        emptyText="No source is assigned to a target yet."
      />
    </>
  );
}
