import { describe, it, expect } from "vitest";
import { pageKey } from "../../src/next/trail";

describe("pageKey", () => {
  it("ignores the section, tab or view shown on a page, so switching one adds no crumb", () => {
    expect(pageKey("/snapshots?view=mount")).toBe("/snapshots");
    expect(pageKey("/snapshots")).toBe("/snapshots");
    expect(pageKey("/policies/edit?path=%2Fa&section=files&tab=x")).toBe("/policies/edit?path=%2Fa");
  });

  it("still tells pages apart by the rest of the query", () => {
    expect(pageKey("/snapshots/dir/k1?repo=a")).not.toBe(pageKey("/snapshots/dir/k1?repo=b"));
  });
});
