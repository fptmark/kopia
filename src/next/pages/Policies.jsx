import React, { useState } from "react";
import { includesText } from "../format";
import Button from "react-bootstrap/Button";
import { Link } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { api } from "../api";
import { useLoad } from "../hooks";
import { loadOverview } from "../policies/overview";
import { NewPairDialog, PairList } from "../policies/PairList";
import { NewTemplateDialog, TemplateList } from "../policies/TemplateList";
import { DriftNotice } from "../policy/Rules";
import { SetsBadges } from "../policy/SetsBadges";
import { rulesBucket, setSections } from "../policy/summary";
import { loadExclusions } from "../exclusions";
import { localOwner, ownerName } from "../snapshots";
import { CliCommand, DataTable, Loaded, Page, Panel, SearchBox, Select, Toolbar } from "../ui";

const VIEWS = [
  ["applicable", "Policies that apply here"],
  ["local", "This user's folders"],
  ["all", "All policies"],
  ["global", "Global policy"],
  ["users", "Per-user policies"],
  ["hosts", "Per-host policies"],
];

function describe(t) {
  if (!t.host && !t.userName) {
    return "Global";
  }
  if (!t.userName) {
    return "Host " + t.host;
  }
  if (!t.path) {
    return "User " + ownerName(t);
  }
  return t.path;
}

export function Policies() {
  const state = useLoad(
    () =>
      Promise.all([api.get("/api/v1/policies"), api.get("/api/v1/sources"), loadExclusions()]).then(([p, s, ex]) => ({
        policies: p.data.policies,
        sources: s.data,
        rules: ex.rules,
      })),
    [],
  );
  const overview = useLoad(loadOverview, []);
  const [creating, setCreating] = useState(null); // "source" | "target" | "pair"
  const [view, setView] = useState("applicable");
  const [filter, setFilter] = useState("");

  return (
    <Page
      title="Policies"
      subtitle="The most specific policy wins."
      actions={
        <>
          <Button variant="secondary" onClick={() => setCreating("pair")} data-testid="new-pair">
            New source and target policy
          </Button>
          <Button as={Link} variant="secondary" to="/policies/edit" data-testid="add-policy">
            Add policy
          </Button>
        </>
      }
    >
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
      <h2 className="fs-5">Source and target policies</h2>
      <Loaded state={overview}>{(data) => <PairList data={data} reload={overview.reload} />}</Loaded>
      {(creating === "source" || creating === "target") && overview.data && (
        <NewTemplateDialog level={creating} data={overview.data} onClose={() => setCreating(null)} />
      )}
      {creating === "pair" && overview.data && <NewPairDialog data={overview.data} onClose={() => setCreating(null)} />}
      <h2 className="fs-5">Stored policies</h2>
      <Loaded state={state}>
        {({ policies, sources, rules }) => {
          const me = localOwner(sources);
          const isGlobal = (t) => !t.userName && !t.host && !t.path;
          const isMyHost = (t) => !t.userName && t.host === sources.localHost && !t.path;
          const pick = {
            applicable: (t) => ownerName(t) === me || isMyHost(t) || isGlobal(t),
            local: (t) => ownerName(t) === me,
            all: () => true,
            global: isGlobal,
            users: (t) => !!t.userName && !!t.host && !t.path,
            hosts: (t) => !t.userName && !!t.host && !t.path,
          }[view];

          // rules belong to Global and to this machine's sources; a user, host or foreign policy has none
          const bucketOf = (t) =>
            isGlobal(t)
              ? rulesBucket({ level: "global" })
              : t.path && ownerName(t) === me
                ? rulesBucket({ level: "pair", source: t.path })
                : null;

          const rows = policies.filter((p) => pick(p.target) && includesText(describe(p.target), filter));

          return (
            <>
              <Toolbar>
                <Toolbar.Group label="Show" nowrap>
                  <Select size="sm" aria-label="Show" value={view} onChange={(v) => setView(v)}>
                    {VIEWS.map(([v, l]) => (
                      <option key={v} value={v}>
                        {l}
                      </option>
                    ))}
                  </Select>
                  <SearchBox
                    value={filter}
                    onChange={setFilter}
                    placeholder="Filter by path, user or host"
                    label="Filter policies"
                  />
                </Toolbar.Group>
              </Toolbar>
              <DataTable
                label="policies"
                data={rows}
                getRowId={(p) => p.id}
                initialSort={{ id: "applies", desc: false }}
                emptyText="No policies match."
                columns={[
                  {
                    id: "applies",
                    header: "Applies to",
                    accessor: (p) => describe(p.target),
                    cell: (p) => (
                      <Link
                        to={policyEditorURL(p.target)}
                        className={p.target.path ? "nx-path" : undefined}
                        data-testid="edit-policy"
                      >
                        {describe(p.target)}
                      </Link>
                    ),
                  },
                  {
                    id: "owner",
                    header: "User",
                    accessor: (p) => (p.target.userName ? ownerName(p.target) : "everyone"),
                  },
                  {
                    id: "defined",
                    header: "Sets",
                    cell: (p) => (
                      <SetsBadges
                        sections={setSections(p.policy, rules, bucketOf(p.target))}
                        editorURL={(id) => policyEditorURL(p.target, id)}
                      />
                    ),
                  },
                ]}
              />
              <CliCommand command="policy list" />
            </>
          );
        }}
      </Loaded>
    </Page>
  );
}
