import { describe, it, expect } from "vitest";
import { pageKey } from "../../src/next/trail";

describe("pageKey", () => {
  it("ignores the section, tab or view shown on a page, so switching one adds no crumb", () => {
    expect(pageKey("/snapshots?view=mount")).toBe("/snapshots");
    expect(pageKey("/snapshots")).toBe("/snapshots");
    expect(pageKey("/policies/edit?path=%2Fa&section=files&tab=x")).toBe("/policies/edit?path=%2Fa");
  });

  it("treats a link into Browse (source, target, snapshot) as the Snapshots page itself", () => {
    expect(pageKey("/snapshots?view=browse&source=u%40h%3A%2Fa&repo=r1&snapshot=s1")).toBe("/snapshots");
    // the same names mean a different page elsewhere
    expect(pageKey("/snapshots/single-source?path=%2Fa&repo=r1")).toBe("/snapshots/single-source?path=%2Fa&repo=r1");
  });

  it("still tells pages apart by the rest of the query", () => {
    expect(pageKey("/snapshots/dir/k1?repo=a")).not.toBe(pageKey("/snapshots/dir/k1?repo=b"));
  });
});
