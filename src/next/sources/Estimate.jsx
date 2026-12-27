import React from "react";
import Button from "react-bootstrap/Button";
import { formatCount } from "../format";
import { POLL, useLoad } from "../hooks";
import { cancelTask, isRunning, loadTask } from "../tasks";
import { Busy, Panel, SizeText, Stat, Stats } from "../ui";

/** The result of an estimate: what a snapshot of the folder would hold, with the counts of what is left out. */
export function Estimate({ taskId }) {
  const { data: task } = useLoad(() => loadTask(taskId), [taskId], { refreshMs: POLL.now, until: (t) => !!t.endTime });

  if (!task?.counters) {
    return <Busy />;
  }
  const c = (k) => task.counters[k]?.value ?? 0;
  const running = isRunning(task);

  return (
    <Panel
      title={running ? "Estimating" : "Estimate"}
      data-testid="estimate-result"
      actions={
        running && (
          <Button size="sm" variant="secondary" onClick={() => cancelTask(task.id)}>
            Cancel
          </Button>
        )
      }
    >
      <Stats>
        <Stat
          label="Size"
          value={<SizeText bytes={c("Bytes")} />}
          note={
            <>
              <SizeText bytes={c("Excluded Bytes")} /> excluded
            </>
          }
        />
        <Stat label="Files" value={formatCount(c("Files"))} note={`${formatCount(c("Excluded Files"))} excluded`} />
        <Stat
          label="Folders"
          value={formatCount(c("Directories"))}
          note={`${formatCount(c("Excluded Directories"))} excluded`}
        />
        <Stat label="Errors" value={formatCount(c("Errors"))} note={`${formatCount(c("Ignored Errors"))} ignored`} />
      </Stats>
    </Panel>
  );
}
