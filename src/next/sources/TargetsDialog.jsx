import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import { Link } from "react-router";
import { policyEditorURL } from "../../utils/policyutil";
import { useLoad } from "../hooks";
import { TemplateChips } from "../policy/TemplateChips";
import { repoLabel, repoNameIn } from "../repos";
import { listPairs } from "../templates";
import { DataTable, Dialog, FromLink, Muted, Notice } from "../ui";
import { AddPairDialog } from "./AddPairDialog";
import { RemoveTargetDialog } from "./SourceDialogs";

/**
 * Every target for one source, each changed on its own row as you click: a target in use shows the templates its
 * policy uses and can be edited or removed, one not in use can be added. There is no Save -- each action is its
 * own confirmed step. group is the Sources page's entry ({source, repos}) and onChanged tells that page to reload.
 */
export function TargetsDialog({ group, repos, onClose, onChanged }) {
  const source = group.source;
  const pairs = useLoad(listPairs, [group.repos.length]);
  const [adding, setAdding] = useState(null); // repoId
  const [removing, setRemoving] = useState(null); // repoId
  const [unscheduled, setUnscheduled] = useState([]); // repoIds just added with no snapshot schedule

  const changed = () => {
    pairs.reload();
    onChanged();
  };

  if (adding) {
    return (
      <AddPairDialog
        source={source}
        repoId={adding}
        repos={repos}
        onClose={() => setAdding(null)}
        onAdded={(r) => {
          setAdding(null);
          setUnscheduled((u) => (r.unscheduled ? [...u, r.repoId] : u));
          changed();
        }}
      />
    );
  }

  if (removing) {
    return (
      <RemoveTargetDialog
        source={source}
        repoId={removing}
        repoName={repoNameIn(repos, removing)}
        onClose={() => setRemoving(null)}
        onRemoved={() => {
          setRemoving(null);
          setUnscheduled((u) => u.filter((id) => id !== removing));
          changed();
        }}
      />
    );
  }

  const assigned = (id) => group.repos.some((r) => r.repoId === id);
  const templatesOf = (id) => pairs.data?.find((p) => p.source === source.path && p.repoId === id)?.templates ?? [];

  const columns = [
    {
      id: "target",
      header: "Target",
      cell: (r) => (
        <span className="nx-stack">
          <span>{repoLabel(r)}</span>
          {r.description && <span className="nx-muted small">{r.description}</span>}
        </span>
      ),
    },
    {
      id: "templates",
      header: "Policy uses",
      cell: (r) =>
        assigned(r.id) ? <TemplateChips templates={templatesOf(r.id)} repos={repos} /> : <Muted>not used</Muted>,
    },
    {
      id: "actions",
      header: "",
      align: "end",
      cell: (r) =>
        assigned(r.id) ? (
          <span className="nx-row">
            <Button
              as={Link}
              size="sm"
              variant="secondary"
              data-testid={"edit-policy-" + r.id}
              to={policyEditorURL(source, "", r.id)}
            >
              Edit policy
            </Button>
            <Button size="sm" variant="danger" data-testid={"remove-target-" + r.id} onClick={() => setRemoving(r.id)}>
              Remove
            </Button>
          </span>
        ) : (
          <Button size="sm" variant="primary" data-testid={"add-target-" + r.id} onClick={() => setAdding(r.id)}>
            Add target
          </Button>
        ),
    },
  ];

  return (
    <Dialog
      title={<>Targets for {source.path}</>}
      size="lg"
      onClose={onClose}
      footer={
        <Button variant="secondary" onClick={onClose}>
          Close
        </Button>
      }
    >
      {unscheduled.map((id) => (
        <Notice key={id} kind="warning" onClose={() => setUnscheduled((u) => u.filter((x) => x !== id))}>
          {repoNameIn(repos, id)} has no snapshot schedule, so nothing backs up there until one is set.{" "}
          <FromLink to={policyEditorURL(source, "scheduling", id)} data-testid={"set-schedule-" + id}>
            Set schedule
          </FromLink>
        </Notice>
      ))}
      <DataTable
        label="targets"
        data={repos}
        columns={columns}
        getRowId={(r) => r.id}
        paged={false}
        compact
        emptyText="No targets yet. Add one on the Targets page."
      />
    </Dialog>
  );
}
