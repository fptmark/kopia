import React from "react";
import Button from "react-bootstrap/Button";
import { Link } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { useAction, useNotice } from "../hooks";
import { repoNameIn } from "../repos";
import { pairChangeText } from "../policy/PairTemplates";
import { hasTemplate, LEVEL_LABEL, pairCandidates, propagatePair, sameTemplate, setPairTemplates } from "../templates";
import { Check, Chip, DataTable, Muted, NoticeBar, SourceChip } from "../ui";
import { templateExists } from "./overview";

/**
 * One template of one active policy: a tick that includes it (the template's values are applied when it is
 * first included; dropping it removes what it wrote) and a refresh that re-applies its current values.
 */
function TemplateCell({ pair, template, templates, busy, onInclude, onRefresh }) {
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
      <Button
        size="sm"
        variant="secondary"
        className="nx-icon-btn"
        aria-label={`Update ${name}`}
        title={
          included
            ? `Re-apply the ${name} template here, overwriting what it wrote, including changes made by hand`
            : `Tick ${name} to include it first`
        }
        disabled={!included || busy}
        onClick={() => onRefresh(pair, template)}
      >
        {"\u21BB"}
      </Button>
    </div>
  );
}

/** Every source on a target -- its active policy -- with the templates it includes, each updatable on its own. */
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
      { ok: (r) => pairChangeText(r), fail: "Not changed", then: reload },
    );

  const refresh = (p, t) =>
    run(() => propagatePair(p.source.path, p.repoId, [t]), {
      ok: (r) => "Updated. " + pairChangeText(r),
      fail: "Not updated",
      then: reload,
    });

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
        onRefresh={refresh}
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
