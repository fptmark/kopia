import React, { useState } from "react";
import { Link } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { useLoad } from "../hooks";
import { loadRepos } from "../repos";
import { loadExclusions } from "../exclusions";
import { SetsBadges } from "../policy/SetsBadges";
import { rulesBucket, setSections } from "../policy/summary";
import { loadAllSources, sourceString } from "../snapshots";
import { loadTemplate, templateURL } from "../templates";
import { Loaded, StatusBadge } from "../ui";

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
      {({ sources, repos, rules, globalPolicy, sourcePolicies, generated }) => (
        <div className="nx-table-scroll">
          <table className="nx-table w-100" data-testid="template-tree">
            <thead>
              <tr>
                <th>Templates</th>
                <th style={{ width: "10rem" }}>Level</th>
                <th>Sets</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td>
                  <Link to={templateURL("global")} data-testid="template-global">
                    All sources
                  </Link>
                </td>
                <td>
                  <StatusBadge kind="neutral">Global</StatusBadge>
                </td>
                <td>
                  <SetsBadges
                    sections={setSections(globalPolicy, rules, rulesBucket({ level: "global" }))}
                    editorURL={(id) => templateURL("global", "", id)}
                  />
                </td>
              </tr>
              {sources.map(({ source, repos: assigned = [] }) => {
                const id = sourceString(source);
                return (
                  <React.Fragment key={id}>
                    <tr>
                      <td>
                        <button
                          type="button"
                          className="nx-tree-toggle"
                          aria-expanded={!!open[id]}
                          aria-label={(open[id] ? "Collapse " : "Expand ") + source.path}
                          onClick={() => setOpen((o) => ({ ...o, [id]: !o[id] }))}
                        >
                          {open[id] ? "−" : "+"}
                        </button>
                        <Link to={templateURL("source", source.path)} className="nx-path">
                          {source.path}
                        </Link>
                      </td>
                      <td>
                        <StatusBadge kind="info">Source</StatusBadge>
                      </td>
                      <td>
                        <SetsBadges
                          sections={setSections(
                            sourcePolicies[source.path],
                            rules,
                            rulesBucket({ level: "source", source: source.path }),
                          )}
                          editorURL={(sid) => templateURL("source", source.path, sid)}
                        />
                      </td>
                    </tr>
                    {open[id] &&
                      assigned.map((r) => (
                        <tr key={r.repoId} data-testid="template-pair">
                          <td className="nx-tree-child">
                            <Link to={policyEditorURL(source, undefined, r.repoId)}>
                              {repos.find((x) => x.id === r.repoId)?.displayName || r.repoId}
                            </Link>
                          </td>
                          <td className="nx-muted">
                            {generated.has(r.repoId + " " + source.path)
                              ? "from templates"
                              : "not set up from templates"}
                          </td>
                          <td />
                        </tr>
                      ))}
                  </React.Fragment>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </Loaded>
  );
}
