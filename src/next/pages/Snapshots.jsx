import React, { useMemo, useState } from "react";
import { useSearchParams } from "react-router";
import { useLoad } from "../hooks";
import { loadScopeTargets, searchScopes } from "../search";
import { BrowseTab } from "../finder/BrowseTab";
import { SearchTab } from "../finder/SearchTab";
import { Loaded, Page, TabNav } from "../ui";

const TABS = [
  { id: "search", label: "Search" },
  { id: "browse", label: "Browse" },
];

/**
 * Everything that was backed up: search every snapshot by file name, or pick one source on one target to browse a
 * snapshot's folders (and restore it, or part of it, from there). The tab is in the address (?view=), so a tab can be linked to.
 */
export function Snapshots() {
  const [params, setParams] = useSearchParams();
  const view = TABS.some((t) => t.id === params.get("view")) ? params.get("view") : "search";
  // what each target has, loaded once for all the tabs
  const targets = useLoad(loadScopeTargets, []);
  const scopes = useMemo(() => searchScopes(targets.data ?? []), [targets.data]);
  // a link into Browse (a search hit's "Browse snap") names the snapshot: source, Target and snapshot id
  const linked = params.get("snapshot")
    ? { source: params.get("source"), repoId: params.get("repo"), snapshot: params.get("snapshot") }
    : null;
  const linkKey = linked ? [linked.source, linked.repoId, linked.snapshot].join("\u0000") : "";
  // the source and target stay chosen when you move between Search and Browse
  const [choice, setChoice] = useState(linked ? { source: linked.source, repoId: linked.repoId } : {});
  const [seenLink, setSeenLink] = useState(linkKey);
  if (seenLink !== linkKey) {
    setSeenLink(linkKey);
    if (linked) {
      setChoice({ source: linked.source, repoId: linked.repoId });
    }
  }

  return (
    <Page
      title="Snapshots"
      subtitle="Search for files/dirs or browse/restore a snapshot"
      // reached from a search hit: Snapshots (the search) > Browse. Browse picked by hand is the same page as Search.
      trail={linked ? [{ label: "Snapshots", to: "/snapshots" }, { label: "Browse" }] : undefined}
    >
      <TabNav tabs={TABS} active={view} onChange={(id) => setParams({ view: id }, { replace: true })} />
      {view === "search" ? (
        <SearchTab targets={targets} />
      ) : (
        <Loaded state={targets}>
          {() => (
            <BrowseTab
              key={linkKey}
              scopes={scopes}
              choice={choice}
              snapshotId={linked?.snapshot}
              onChoice={setChoice}
            />
          )}
        </Loaded>
      )}
    </Page>
  );
}
