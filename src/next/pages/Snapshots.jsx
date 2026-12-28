import React, { useMemo, useState } from "react";
import { useSearchParams } from "react-router";
import { useLoad } from "../hooks";
import { loadScopeTargets, searchScopes } from "../search";
import { BrowseTab } from "../finder/BrowseTab";
import { MountTab } from "../finder/MountTab";
import { SearchTab } from "../finder/SearchTab";
import { Loaded, Page, TabNav } from "../ui";

const TABS = [
  { id: "search", label: "Search" },
  { id: "browse", label: "Browse" },
  { id: "mount", label: "Mount" },
];

/**
 * Everything that was backed up: search every snapshot by file name, or pick one source on one target to browse
 * its snapshots or mount one as a folder. The tab is in the address (?view=), so a tab can be linked to.
 */
export function Snapshots() {
  const [params, setParams] = useSearchParams();
  const view = TABS.some((t) => t.id === params.get("view")) ? params.get("view") : "search";
  // what each target has, loaded once for all three tabs
  const targets = useLoad(loadScopeTargets, []);
  const scopes = useMemo(() => searchScopes(targets.data ?? []), [targets.data]);
  // the source and target stay chosen when you move between Browse and Mount
  const [choice, setChoice] = useState({});

  return (
    <Page title="Snapshots" subtitle="Find, browse or mount what was backed up.">
      <TabNav tabs={TABS} active={view} onChange={(id) => setParams({ view: id }, { replace: true })} />
      {view === "search" ? (
        <SearchTab targets={targets} />
      ) : (
        <Loaded state={targets}>
          {() =>
            view === "browse" ? (
              <BrowseTab scopes={scopes} choice={choice} onChoice={setChoice} />
            ) : (
              <MountTab scopes={scopes} choice={choice} onChoice={setChoice} />
            )
          }
        </Loaded>
      )}
    </Page>
  );
}
