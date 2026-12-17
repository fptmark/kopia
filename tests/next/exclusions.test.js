import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import {
  addExclusions,
  copyTargetRules,
  describePattern,
  escapeLiteral,
  hasWildcard,
  isPathStyle,
  loadNetRules,
  previewExclusions,
  reconcileExclusions,
  removeExclusion,
} from "../../src/next/exclusions";

vi.mock("axios");

describe("describePattern", () => {
  it("tells any-depth patterns from ones anchored at the source root", () => {
    expect(describePattern("node_modules/")).toMatchObject({ anchored: false, foldersOnly: true, scope: "Any depth" });
    expect(describePattern("*.tmp")).toMatchObject({ anchored: false, foldersOnly: false, wildcard: true });
    expect(describePattern("/Library/Caches")).toMatchObject({ anchored: true, scope: "From the source root" });
    // no leading slash: the house rule is "any depth" even with a slash in the middle (the server's
    // exclusion.ToKopiaSyntax shim is what makes Kopia itself honor this, not just the GUI's own reading).
    expect(describePattern("Projects/**/build/")).toMatchObject({ anchored: false, foldersOnly: true, wildcard: true });
    expect(describePattern("Library/Caches/")).toMatchObject({ anchored: false });
    expect(describePattern(".DS_Store")).toMatchObject({
      anchored: false,
      foldersOnly: false,
      what: "files and folders",
    });
  });

  it("escapes a real name's own wildcard characters, so a pattern built from it stays literal", () => {
    // a real macOS Mail folder: the brackets aren't escaping to spell, they're the actual name
    expect(escapeLiteral("[Gmail].mbox")).toBe("\\[Gmail].mbox");
    expect(escapeLiteral("a*b?c")).toBe("a\\*b\\?c");
    expect(escapeLiteral("Library/Caches")).toBe("Library/Caches"); // no special characters: unchanged
    expect(escapeLiteral("back\\slash")).toBe("back\\\\slash");
  });

  it("tells an escaped wildcard character from a real one", () => {
    expect(hasWildcard("*.tmp")).toBe(true);
    expect(hasWildcard(escapeLiteral("[Gmail].mbox"))).toBe(false);
    expect(hasWildcard("a\\[b]*c")).toBe(true); // the real, unescaped * still counts
    expect(describePattern("/" + escapeLiteral("[Gmail].mbox"))).toMatchObject({ wildcard: false });
  });

  it("calls a pattern with a path in it path style", () => {
    expect(isPathStyle("node_modules/")).toBe(false);
    expect(isPathStyle("Library/Caches/")).toBe(false);
    expect(isPathStyle("/Library/Caches/")).toBe(true);
    expect(isPathStyle("/x")).toBe(true);
  });
});

describe("exclusions API", () => {
  beforeEach(() => {
    axios.get.mockReset().mockResolvedValue({ data: { ok: 1 } });
    axios.post.mockReset().mockResolvedValue({ data: { ok: 2 } });
    axios.delete.mockReset().mockResolvedValue({ data: { ok: 3 } });
  });

  it("sends rules with who added them", async () => {
    await addExclusions([{ source: "/Users/me", pattern: "x/" }], "compare");
    expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions", {
      rules: [{ source: "/Users/me", pattern: "x/" }],
      addedBy: "compare",
    });
  });

  it("removes by id, asks for the net rules of a source, reconciles and previews", async () => {
    await removeExclusion("a b");
    expect(axios.delete).toHaveBeenCalledWith("/api/v1/exclusions/a%20b");

    await loadNetRules("/Users/me");
    expect(axios.get).toHaveBeenCalledWith("/api/v1/exclusions/net", { params: { source: "/Users/me" } });

    await reconcileExclusions();
    expect(axios.post).toHaveBeenLastCalledWith("/api/v1/exclusions/reconcile", {});
    await reconcileExclusions(["/a"]);
    expect(axios.post).toHaveBeenLastCalledWith("/api/v1/exclusions/reconcile", { sources: ["/a"] });

    await previewExclusions("/Users/me", ["a/"]);
    expect(axios.post).toHaveBeenLastCalledWith("/api/v1/exclusions/preview", {
      source: "/Users/me",
      patterns: ["a/"],
    });
  });
});

describe("copyTargetRules", () => {
  beforeEach(() => {
    axios.get.mockReset();
    axios.post.mockReset().mockResolvedValue({ data: { ok: 1 } });
  });

  it("copies one target's own rules into another target's bucket, as one request", async () => {
    axios.get.mockResolvedValue({
      data: {
        rules: [
          { id: "1", source: "/Users/me/Downloads", repoId: "s3", type: "exclude", pattern: "*.zip", order: 0 },
          { id: "2", source: "/Users/me/Downloads", repoId: "s3", type: "exclude", pattern: "*.jpg", order: 1 },
          // a different target's own rule, and a Global-level rule for the same source: neither belongs to s3
          { id: "3", source: "/Users/me/Downloads", repoId: "other", type: "exclude", pattern: "*.pdf", order: 0 },
          { id: "4", source: "/Users/me/Downloads", repoId: "", type: "exclude", pattern: "*.tmp", order: 0 },
        ],
      },
    });

    await copyTargetRules("/Users/me/Downloads", "s3", "local-fs");

    expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/local-fs/exclusions", {
      rules: [
        { level: "target", source: "/Users/me/Downloads", pattern: "*.zip", type: "exclude", note: undefined },
        { level: "target", source: "/Users/me/Downloads", pattern: "*.jpg", type: "exclude", note: undefined },
      ],
      addedBy: "manual",
    });
  });

  it("does nothing when the source target has no rules of its own", async () => {
    axios.get.mockResolvedValue({ data: { rules: [] } });

    await copyTargetRules("/Users/me/Downloads", "s3", "local-fs");

    expect(axios.post).not.toHaveBeenCalled();
  });
});
