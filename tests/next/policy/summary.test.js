import { describe, it, expect } from "vitest";
import { hasRules, rulesBucket, setSections } from "../../../src/next/policy/summary";

const rule = (source, repoId, pattern = "x/") => ({ source, repoId, pattern, type: "exclude" });

describe("rulesBucket", () => {
  it("maps each level to the bucket its rules are kept in", () => {
    expect(rulesBucket({ level: "global" })).toEqual({ source: "", repoId: "" });
    expect(rulesBucket({ level: "source", source: "/a" })).toEqual({ source: "/a", repoId: "" });
    expect(rulesBucket({ level: "target", repoId: "r1" })).toEqual({ source: "", repoId: "r1" });
    expect(rulesBucket({ level: "pair", source: "/a", repoId: "r1" })).toEqual({ source: "/a", repoId: "r1" });
  });
});

describe("hasRules", () => {
  const rules = [rule("", ""), rule("/a", "r1")];
  it("looks only in the bucket it is given", () => {
    expect(hasRules(rules, rulesBucket({ level: "global" }))).toBe(true);
    expect(hasRules(rules, rulesBucket({ level: "source", source: "/a" }))).toBe(false);
    expect(hasRules(rules, rulesBucket({ level: "pair", source: "/a", repoId: "r1" }))).toBe(true);
    expect(hasRules(rules, rulesBucket({ level: "pair", source: "/a", repoId: "r2" }))).toBe(false);
  });
  it("takes a source on any target when no target is named", () => {
    expect(hasRules(rules, rulesBucket({ level: "pair", source: "/a" }))).toBe(true);
    expect(hasRules(rules, rulesBucket({ level: "pair", source: "/b" }))).toBe(false);
  });
});

describe("setSections", () => {
  it("lists what the policy sets, then Rules when the bucket has any", () => {
    const sets = setSections(
      { retention: { keepDaily: 3 }, files: {} },
      [rule("", "")],
      rulesBucket({ level: "global" }),
    );
    expect(sets.map((s) => s.label)).toEqual(["Retention", "Rules"]);
    expect(sets.at(-1).id).toBe("rules");
  });
  it("has no Rules without a bucket or without rules in it", () => {
    expect(setSections({ retention: { keepDaily: 3 } }, [rule("", "")], null).map((s) => s.label)).toEqual([
      "Retention",
    ]);
    expect(setSections({}, [], rulesBucket({ level: "global" }))).toEqual([]);
  });
});
