import React, { useState } from "react";
import { Link } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { useLoad } from "../hooks";
import { loadRepos, repoNameIn } from "../repos";
import { loadExclusions } from "../exclusions";
import { SetsBadges } from "../policy/SetsBadges";
import { rulesBucket, setSections } from "../policy/summary";
import { loadAllSources, sourceString } from "../snapshots";
import { loadTemplate, templateURL } from "../templates";
import { DataTable, Loaded, StatusBadge } from "../ui";

/**
 * The template hierarchy: the global template, then one group per source folder (its source template),
 * opening to the source's targets (each one's actual policy).
 */
export function TemplateTree() {
  const state = useLoad(
    () =>
      Promise.all([loadAllSources(), loadRepos(), loadTemplate("global"), loadExclusions()]).then(
        async ([s, repos, global, ex]) => {
          const sources = s?.sources ?? [];
          const templates = await Promise.all(sources.map(({ source }) => loadTemplate("source", source.path)));
          return {
            sources,
            repos: repos ?? [],
            rules: ex.rules,
            globalPolicy: global?.policy,
            sourcePolicies: Object.fromEntries(sources.map(({ source }, i) => [source.path, templates[i].policy])),
            generated: new Set((global?.targets ?? []).map((t) => t.repoId + " " + t.source)),
          };
        },
      ),
    [],
  );
  const [open, setOpen] = useState({});

  return (
    <Loaded state={state}>
      {({ sources, repos, rules, globalPolicy, sourcePolicies, generated }) => {
        // one flat list: the global template, each source, and under an opened source its targets
        const rows = [{ key: "global", kind: "global" }];
        for (const { source, repos: assigned = [] } of sources) {
          const id = sourceString(source);
          rows.push({ key: id, kind: "source", source, id });
          if (open[id]) {
            for (const r of assigned) {
              rows.push({ key: id + " " + r.repoId, kind: "pair", source, repoId: r.repoId });
            }
          }
        }

        const columns = [
          {
            id: "template",
            header: "Templates",
            cell: (row) => {
              if (row.kind === "global") {
                return (
                  <Link to={templateURL("global")} data-testid="template-global">
                    All sources
                  </Link>
                );
              }
              if (row.kind === "source") {
                return (
                  <>
                    <button
                      type="button"
                      className="nx-tree-toggle"
                      aria-expanded={!!open[row.id]}
                      aria-label={(open[row.id] ? "Collapse " : "Expand ") + row.source.path}
                      onClick={() => setOpen((o) => ({ ...o, [row.id]: !o[row.id] }))}
                    >
                      {open[row.id] ? "−" : "+"}
                    </button>
                    <Link to={templateURL("source", row.source.path)} className="nx-path">
                      {row.source.path}
                    </Link>
                  </>
                );
              }
              return (
                <span className="nx-tree-child">
                  <Link to={policyEditorURL(row.source, undefined, row.repoId)}>{repoNameIn(repos, row.repoId)}</Link>
                </span>
              );
            },
          },
          {
            id: "level",
            header: "Level",
            width: "10rem",
            cell: (row) =>
              row.kind === "global" ? (
                <StatusBadge kind="neutral">Global</StatusBadge>
              ) : row.kind === "source" ? (
                <StatusBadge kind="info">Source</StatusBadge>
              ) : (
                <span className="nx-muted">
                  {generated.has(row.repoId + " " + row.source.path) ? "from templates" : "not set up from templates"}
                </span>
              ),
          },
          {
            id: "sets",
            header: "Sets",
            cell: (row) =>
              row.kind === "global" ? (
                <SetsBadges
                  sections={setSections(globalPolicy, rules, rulesBucket({ level: "global" }))}
                  editorURL={(id) => templateURL("global", "", id)}
                />
              ) : row.kind === "source" ? (
                <SetsBadges
                  sections={setSections(
                    sourcePolicies[row.source.path],
                    rules,
                    rulesBucket({ level: "source", source: row.source.path }),
                  )}
                  editorURL={(id) => templateURL("source", row.source.path, id)}
                />
              ) : null,
          },
        ];

        return (
          <DataTable
            label="template tree"
            data={rows}
            columns={columns}
            getRowId={(r) => r.key}
            rowProps={(r) => (r.kind === "pair" ? { "data-testid": "template-pair" } : {})}
            paged={false}
            emptyText="No templates."
          />
        );
      }}
    </Loaded>
  );
}
