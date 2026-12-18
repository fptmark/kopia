import React, { useState } from "react";
import { includesText } from "../format";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import { Link } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { api } from "../api";
import { useLoad } from "../hooks";
import { SECTIONS } from "../policy/fields";
import { TemplateTree } from "./TemplateTree";
import { DriftNotice } from "../policy/Rules";
import { hasValue } from "../policy/helpers";
import { ownerName } from "../snapshots";
import { CliCommand, DataTable, Loaded, Page, SearchBox, StatusBadge, Toolbar } from "../ui";

const VIEWS = [
  ["applicable", "Policies that apply here"],
  ["local", "This user's folders"],
  ["all", "All policies"],
  ["global", "Global policy"],
  ["users", "Per-user policies"],
  ["hosts", "Per-host policies"],
];

// A few policy sections have no editor tab yet, so they can't borrow a label from SECTIONS below.
const SECTIONS_WITHOUT_A_TAB_YET = {
  metadataCompression: "Metadata compression",
  splitter: "Splitter",
  osSnapshots: "OS snapshots",
};

// The label and editor tab id for each section, keyed by that section's own field's top-level key, so
// renaming a tab there keeps this in sync instead of drifting into a second hand-written list. A section
// without an editor tab yet has no id, so its chip below renders as plain text instead of a link.
const SECTION_BY_KEY = SECTIONS.reduce((out, s) => {
  const key = s.fields[0]?.path.split(".")[0];
  return key ? { ...out, [key]: { label: s.label, id: s.id } } : out;
}, Object.fromEntries(Object.entries(SECTIONS_WITHOUT_A_TAB_YET).map(([k, label]) => [k, { label }])));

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

/** Which sections of a policy have anything set: its editor label, and tab id when it has one. */
function definedSections(policy) {
  return Object.entries(policy || {})
    .filter(([, v]) => hasValue(v))
    .map(([k]) => ({ key: k, ...(SECTION_BY_KEY[k] ?? { label: k }) }));
}

export function Policies() {
  const state = useLoad(
    () =>
      Promise.all([api.get("/api/v1/policies"), api.get("/api/v1/sources")]).then(([p, s]) => ({
        policies: p.data.policies,
        sources: s.data,
      })),
    [],
  );
  const [view, setView] = useState("applicable");
  const [filter, setFilter] = useState("");

  return (
    <Page
      title="Policies"
      subtitle="The most specific policy wins."
      actions={
        <Button as={Link} variant="primary" to="/policies/edit" data-testid="add-policy">
          Add policy
        </Button>
      }
    >
      <DriftNotice />
      <TemplateTree />
      <h2 className="fs-5">Stored policies</h2>
      <Loaded state={state}>
        {({ policies, sources }) => {
          const me = sources.localUsername + "@" + sources.localHost;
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

          const rows = policies.filter((p) => pick(p.target) && includesText(describe(p.target), filter));

          return (
            <>
              <Toolbar>
                <Toolbar.Group label="Show" nowrap>
                  <Form.Select size="sm" aria-label="Show" value={view} onChange={(e) => setView(e.target.value)}>
                    {VIEWS.map(([v, l]) => (
                      <option key={v} value={v}>
                        {l}
                      </option>
                    ))}
                  </Form.Select>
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
                      <span className="nx-inline">
                        {definedSections(p.policy).map((s) =>
                          s.id ? (
                            <Link key={s.key} className="nx-badge neutral" to={policyEditorURL(p.target, s.id)}>
                              {s.label}
                            </Link>
                          ) : (
                            <StatusBadge key={s.key} kind="neutral">
                              {s.label}
                            </StatusBadge>
                          ),
                        )}
                      </span>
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
