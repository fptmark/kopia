import { describe, it, expect } from "vitest";
import { chipKind, chipStatusDetail, rollup, verifyTip } from "../../../src/next/sources/status";
import { lastPathSegment } from "../../../src/next/snapshots";

const snap = (extra = {}) => ({ startTime: "2026-12-01T00:00:00Z", stats: { totalSize: 10 }, ...extra });

describe("target status", () => {
  it("reads healthy, warning and problem states", () => {
    expect(chipKind({ lastSnapshot: snap() })).toBe("ok");
    expect(chipKind({ lastSnapshot: snap(), status: "PAUSED" })).toBe("warn");
    expect(chipKind({ lastSnapshot: snap(), overdue: true })).toBe("err");
    expect(chipKind({ lastSnapshot: snap(), lastAttemptFailed: true })).toBe("err");
    expect(chipKind({})).toBe("err");
    expect(chipKind(undefined)).toBe("warn");
    expect(chipStatusDetail({ lastSnapshot: snap(), lastRun: "x", lastRunUnchanged: true })).toBe("Checked, unchanged");
  });

  it("rolls up size over complete snapshots only, and the newest start", () => {
    const repos = [
      { status: { lastSnapshot: snap({ startTime: "2026-12-02T00:00:00Z" }) } },
      { status: { lastSnapshot: snap({ incomplete: "canceled", stats: { totalSize: 99 } }) } },
      { status: {} },
    ];
    expect(rollup(repos)).toEqual({ totalSize: 10, newest: "2026-12-02T00:00:00Z" });
    expect(rollup([{ status: {} }])).toEqual({ totalSize: undefined, newest: null });
  });

  it("describes what a verification covered", () => {
    expect(verifyTip({ mode: "new" })).toBe("New data");
    expect(verifyTip({ mode: "sample", percent: 5 })).toBe("5% of all files");
    expect(verifyTip({ mode: "all" })).toBe("All files");
  });

  it("takes the last folder name of a path", () => {
    expect(lastPathSegment("/Users/me/Downloads")).toBe("Downloads");
    expect(lastPathSegment("/Users/me/Downloads/")).toBe("Downloads");
    expect(lastPathSegment("C:\\Users\\me")).toBe("me");
    expect(lastPathSegment("/")).toBe("/");
  });
});
