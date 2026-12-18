// What the Policies page shows: every template (with what it sets), every source on a target (with the templates
// it uses), and what the pages around them need to name and link them.
import { loadExclusions } from "../exclusions";
import { loadRepos } from "../repos";
import { loadAllSources } from "../snapshots";
import { listPairs, listTemplates, loadTemplate, sameTemplate } from "../templates";

export async function loadOverview() {
  const [templates, repos, ex, all, pairs] = await Promise.all([
    listTemplates(),
    loadRepos(),
    loadExclusions(),
    loadAllSources(),
    listPairs(),
  ]);
  const withPolicy = await Promise.all(
    templates.map((t) => loadTemplate(t.level, t.key).then((d) => ({ ...t, policy: d.policy }))),
  );
  const sources = all?.sources ?? [];

  // every source on every target it is assigned to, whether or not it uses a template
  const rows = sources.flatMap(({ source, repos: assigned = [] }) =>
    assigned.map((r) => ({
      source,
      repoId: r.repoId,
      templates: pairs.find((p) => p.source === source.path && p.repoId === r.repoId)?.templates ?? [],
    })),
  );

  return { templates: withPolicy, repos, rules: ex.rules, sources, pairs: rows };
}

/** Whether a template with this name has been created. */
export const templateExists = (templates, t) => t.level === "global" || templates.some((x) => sameTemplate(x, t));
