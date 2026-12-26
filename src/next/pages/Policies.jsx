import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { useLoad } from "../hooks";
import { loadOverview } from "../policies/overview";
import { PairList } from "../policies/PairList";
import { NewTemplateDialog, TemplateList } from "../policies/TemplateList";
import { DriftNotice } from "../policy/Rules";
import { Loaded, Page, Panel } from "../ui";

export function Policies() {
  const overview = useLoad(loadOverview, []);
  const [creating, setCreating] = useState(null); // "source" | "target"

  return (
    <Page title="Policies" subtitle="The most specific policy wins.">
      <DriftNotice />
      <Panel
        title="Templates"
        note="One Global template, one per source and one per target. A source on a target uses any of the three; the most specific one wins a setting they both set."
        flush
        actions={
          <>
            <Button
              variant="secondary"
              size="sm"
              disabled={!overview.data}
              onClick={() => setCreating("source")}
              data-testid="add-source-template"
            >
              Add source template
            </Button>
            <Button
              variant="secondary"
              size="sm"
              disabled={!overview.data}
              onClick={() => setCreating("target")}
              data-testid="add-target-template"
            >
              Add target template
            </Button>
          </>
        }
      >
        <Loaded state={overview}>{(data) => <TemplateList data={data} reload={overview.reload} />}</Loaded>
      </Panel>
      <Panel
        title="Active policies"
        note="What governs each source on each target. Tick a template to include it; the refresh button re-applies its current values."
        flush
      >
        <Loaded state={overview}>{(data) => <PairList data={data} reload={overview.reload} />}</Loaded>
      </Panel>
      {(creating === "source" || creating === "target") && overview.data && (
        <NewTemplateDialog level={creating} data={overview.data} onClose={() => setCreating(null)} />
      )}
    </Page>
  );
}
