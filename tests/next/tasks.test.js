import { describe, test, expect } from "vitest";
import { groupHealthCheckRuns, healthCheckSources, HEALTH_CHECK_DESCRIPTION } from "../../src/next/tasks";

const healthCheckTask = (id, startTime, errorMessage, counters) => ({
  id,
  kind: "Verify",
  description: HEALTH_CHECK_DESCRIPTION,
  status: "FAILED",
  startTime,
  errorMessage,
  counters,
});

describe("healthCheckSources", () => {
  test("parses Source: counters into source objects", () => {
    const t = healthCheckTask("1", "2026-11-19T08:44:00Z", "Snapshots are recent", {
      "Source: mark@host:/Applications": { value: 1 },
    });
    expect(healthCheckSources(t)).toEqual([{ userName: "mark", host: "host", path: "/Applications" }]);
  });

  test("returns nothing for a task with no Source counters", () => {
    expect(healthCheckSources(healthCheckTask("1", "2026-11-19T08:44:00Z", "x", { "No changes": { value: 1 } }))).toEqual([]);
    expect(healthCheckSources(healthCheckTask("1", "2026-11-19T08:44:00Z", "x", undefined))).toEqual([]);
  });
});

describe("groupHealthCheckRuns", () => {
  test("collapses adjacent health-check failures with the same error into one row", () => {
    const tasks = [
      healthCheckTask("3", "2026-11-19T09:04:00Z", "Snapshots are recent"),
      healthCheckTask("2", "2026-11-19T08:54:00Z", "Snapshots are recent"),
      healthCheckTask("1", "2026-11-19T08:44:00Z", "Snapshots are recent"),
    ];

    const grouped = groupHealthCheckRuns(tasks);
    expect(grouped).toHaveLength(1);
    expect(grouped[0].id).toBe("3"); // the newest member represents the row
    expect(grouped[0].healthCheckGroup).toBe(true);
    expect(grouped[0].groupCount).toBe(3);
    expect(grouped[0].firstStartTime).toBe("2026-11-19T08:44:00Z"); // the oldest member
  });

  test("does not merge across real work in between, or a different error", () => {
    const snapshot = { id: "mid", kind: "Snapshot", description: "mark@host:/home at 2026-11-19T08:50:00Z", startTime: "2026-11-19T08:50:00Z" };
    const tasks = [
      healthCheckTask("3", "2026-11-19T09:04:00Z", "Snapshots are recent"),
      snapshot,
      healthCheckTask("1", "2026-11-19T08:44:00Z", "Snapshots are recent"),
    ];

    const grouped = groupHealthCheckRuns(tasks);
    expect(grouped).toHaveLength(3);
    expect(grouped[0].groupCount).toBe(1);
    expect(grouped[2].groupCount).toBe(1);

    const differentError = [
      healthCheckTask("2", "2026-11-19T08:54:00Z", "Snapshots skip no unexpected files"),
      healthCheckTask("1", "2026-11-19T08:44:00Z", "Snapshots are recent"),
    ];
    expect(groupHealthCheckRuns(differentError)).toHaveLength(2);
  });

  test("leaves a single occurrence flagged but with groupCount 1, and non-health-check tasks untouched", () => {
    const tasks = [healthCheckTask("1", "2026-11-19T08:44:00Z", "Snapshots are recent")];
    const grouped = groupHealthCheckRuns(tasks);
    expect(grouped[0].groupCount).toBe(1);
    expect(grouped[0].healthCheckGroup).toBe(true);

    const snapshot = { id: "s", kind: "Snapshot", description: "x", startTime: "t" };
    expect(groupHealthCheckRuns([snapshot])).toEqual([snapshot]);
  });
});
