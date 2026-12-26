import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { DriftNotice, RulesPanel, TemplateRulesPanel, splitPatterns } from "../../../src/next/policy/Rules";

vi.mock("axios");

const rule = (id, pattern, extra = {}) => ({ id, source: "", pattern, type: "exclude", order: 0, ...extra });

const exclusions = (over = {}) => ({ imported: true, rules: [], removed: [], sources: [], drift: [], ...over });

function serve(data) {
  axios.get.mockImplementation((url) =>
    Promise.resolve({
      data: url === "/api/v1/exclusions/respect-upstream" ? { respectsUpstream: true } : exclusions(data),
    }),
  );
}

const renderPage = (element = <TemplateRulesPanel level="global" source="" repoId="" />) => {
  const router = createMemoryRouter([{ path: "*", element }]);
  return render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

const rowOf = (pattern) => screen.getByText(pattern, { selector: "td *" }).closest("tr");
const shown = (pattern) => waitFor(() => expect(rowOf(pattern)).toBeInTheDocument());

const type = (label, value) => fireEvent.change(screen.getByLabelText(label), { target: { value } });

describe("rules in a policy", () => {
  beforeEach(() => {
    axios.get.mockReset();
    axios.post.mockReset().mockResolvedValue({ data: {} });
    axios.put.mockReset().mockResolvedValue({ data: {} });
    axios.delete.mockReset().mockResolvedValue({ data: {} });
  });

  it("lists global rules of every type, Ignore errors included", async () => {
    serve({
      rules: [
        rule("g1", "node_modules/"),
        rule("g2", "keep.log", { type: "include", order: 1 }),
        rule("i1", "*.lock", { type: "ignore", order: 2 }),
        rule("s1", "/only-here", { source: "/Users/me" }),
      ],
    });
    renderPage();
    await shown("node_modules/");

    expect(rowOf("node_modules/")).toHaveTextContent("Exclude");
    expect(rowOf("keep.log")).toHaveTextContent("Include");
    expect(rowOf("*.lock")).toHaveTextContent("Ignore errors");
    expect(screen.queryByText("/only-here")).not.toBeInTheDocument();
  });

  it("lists only a source's own rules in its template", async () => {
    serve({
      rules: [rule("g1", "node_modules/"), rule("i1", "/Library/x", { type: "ignore", source: "/Users/me" })],
    });
    renderPage(<TemplateRulesPanel level="source" source="/Users/me" repoId="" />);
    await shown("/Library/x");
    expect(screen.queryByText("node_modules/")).not.toBeInTheDocument();
    expect(screen.queryByLabelText(/^Respect /)).not.toBeInTheDocument();
    expect(screen.queryByTestId("effective-rules")).not.toBeInTheDocument();
  });

  it("offers no Respect switch on a source's policy on a target either", async () => {
    serve({ rules: [rule("t1", "*.iso", { source: "/Users/me", repoId: "s3" })] });
    renderPage(<RulesPanel source="/Users/me" repoId="s3" />);
    await shown("*.iso");
    expect(screen.queryByLabelText(/^Respect /)).not.toBeInTheDocument();
  });

  it("shows what is in effect for a source on a target", async () => {
    serve({ rules: [rule("g1", "node_modules/"), rule("t1", "*.iso", { source: "/Users/me", repoId: "s3" })] });
    renderPage(<RulesPanel source="/Users/me" repoId="s3" />);
    await waitFor(() => expect(screen.getByTestId("effective-rules")).toBeInTheDocument());
    const effective = within(screen.getByTestId("effective-rules"));
    expect(effective.getByText("node_modules/")).toBeInTheDocument();
    expect(effective.getByText("*.iso")).toBeInTheDocument();
  });

  it("lists each rule of a source on a target with the template it came from", async () => {
    serve({
      rules: [
        rule("g1", "node_modules/"),
        rule("p1", "*.iso", { source: "/Users/me", repoId: "s3", templateLevel: "source", templateKey: "/Users/me" }),
        rule("p2", "by-hand/", { source: "/Users/me", repoId: "s3", order: 1 }),
      ],
    });
    renderPage(<RulesPanel source="/Users/me" repoId="s3" />);
    await shown("*.iso");

    expect(within(rowOf("*.iso")).getByText("Source /Users/me")).toBeInTheDocument();
    expect(within(rowOf("by-hand/")).getByText("manual")).toBeInTheDocument();

    // a rule it follows live from Global is listed apart, read only, and named for its template
    const inherited = within(screen.getByTestId("inherited-rules"));
    expect(inherited.getByText("node_modules/")).toBeInTheDocument();
    expect(inherited.getByText("Global")).toBeInTheDocument();
    expect(inherited.queryByText("Edit")).not.toBeInTheDocument();
  });

  it("adds an Exclude rule", async () => {
    serve();
    renderPage();
    await waitFor(() => expect(screen.getByLabelText("Pattern")).toBeInTheDocument());

    type("Pattern", "*.tmp");
    fireEvent.click(screen.getByText("Add rule"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions", {
        rules: [{ level: "global", source: "", pattern: "*.tmp", type: "exclude" }],
        addedBy: "manual",
      }),
    );
    await waitFor(() => expect(screen.getByText("Added *.tmp.")).toBeInTheDocument());
  });

  it("splits what is typed at spaces, commas, semicolons and line breaks, except inside quotes", () => {
    expect(splitPatterns("*.jpg *.zip,*.pdf; *.tmp\n*.bak")).toEqual(["*.jpg", "*.zip", "*.pdf", "*.tmp", "*.bak"]);
    expect(splitPatterns('"/Library/Application Support/Claude/" node_modules/')).toEqual([
      "/Library/Application Support/Claude/",
      "node_modules/",
    ]);
    expect(splitPatterns("  ,; ")).toEqual([]);
  });

  it("adds one rule for each pattern typed, whatever separates them", async () => {
    serve();
    renderPage();
    await waitFor(() => expect(screen.getByLabelText("Pattern")).toBeInTheDocument());

    type("Pattern", "*.pdf *.jpg; *.zip");
    expect(screen.getByText("Add 3 rules")).toBeInTheDocument();
    fireEvent.click(screen.getByText("Add 3 rules"));

    await waitFor(() => expect(axios.post).toHaveBeenCalledTimes(3));
    expect(axios.post.mock.calls.map((c) => c[1].rules[0].pattern)).toEqual(["*.pdf", "*.jpg", "*.zip"]);
  });

  it("adds an Ignore-errors rule with its own kind and expiry", async () => {
    serve();
    renderPage();
    await waitFor(() => expect(screen.getByLabelText("Pattern")).toBeInTheDocument());

    type("Type", "ignore");
    type("Pattern", "/Library/Caches/plugin.cache");
    type("Error kind", "busy");
    type("Ignore for", "30");
    fireEvent.click(screen.getByText("Add rule"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/ignored-errors", {
        source: "",
        pattern: "/Library/Caches/plugin.cache",
        kind: "busy",
        expiresDays: 30,
      }),
    );
  });

  it("edits an Ignore-errors rule in place", async () => {
    serve({ rules: [rule("i1", "/old", { type: "ignore", kind: "permission" })] });
    renderPage();
    await shown("/old");

    fireEvent.click(screen.getByText("Edit"));
    const dialog = within(screen.getByRole("dialog"));
    fireEvent.change(dialog.getByLabelText("Pattern"), { target: { value: "/new" } });
    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() =>
      expect(axios.put).toHaveBeenCalledWith("/api/v1/ignored-errors/i1", {
        pattern: "/new",
        kind: "permission",
        expiresDays: 0,
      }),
    );
  });

  it("removes the ticked rules with one click, only after confirming", async () => {
    serve({ rules: [rule("a", "*.pdf"), rule("b", "*.jpg", { order: 1 }), rule("c", "*.zip", { order: 2 })] });
    renderPage();
    await shown("*.pdf");

    expect(screen.getByTestId("remove-selected")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Remove" })).not.toBeInTheDocument();
    const ticks = screen.getAllByRole("checkbox");
    fireEvent.click(ticks[0]); // *.zip, the strongest, is listed first
    fireEvent.click(ticks[2]); // *.pdf
    expect(screen.getByTestId("remove-selected")).toHaveTextContent("Remove 2 selected");

    fireEvent.click(screen.getByTestId("remove-selected"));
    expect(axios.delete).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledTimes(2));
    expect(axios.delete).toHaveBeenCalledWith("/api/v1/exclusions/c");
    expect(axios.delete).toHaveBeenCalledWith("/api/v1/exclusions/a");
    expect(axios.delete).not.toHaveBeenCalledWith("/api/v1/exclusions/b");
  });

  it("lists the strongest rule first, and moves a rule up to raise its priority", async () => {
    // stored weakest first: the later a rule, the stronger it is
    serve({ rules: [rule("g2", "second", { order: 1 }), rule("g1", "first")] });
    renderPage();
    await shown("first");

    const rows = screen.getAllByRole("row").map((r) => r.textContent);
    expect(rows.findIndex((t) => t.includes("second"))).toBeLessThan(rows.findIndex((t) => t.includes("first")));

    expect(screen.getByLabelText("Move second up")).toBeDisabled();
    expect(screen.getByLabelText("Move first down")).toBeDisabled();
    // raising the weaker one is a later place in the stored order
    fireEvent.click(screen.getByLabelText("Move first up"));
    await waitFor(() => expect(axios.put).toHaveBeenCalledWith("/api/v1/exclusions/g1/move", { direction: "down" }));
  });

  it("restores a removed rule, listing only those removed from this bucket", async () => {
    serve({
      removed: [
        rule("r1", "old.iso", { removedAt: "2026-10-22T10:00:00Z" }),
        rule("r2", "other.iso", { source: "/Users/me", removedAt: "2026-10-22T10:00:00Z" }),
      ],
    });
    renderPage();
    await waitFor(() => expect(screen.getByText("Removed rules (1)")).toBeInTheDocument());
    expect(screen.queryByText("other.iso")).not.toBeInTheDocument();

    fireEvent.click(screen.getByText("Restore"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions/r1/restore", {}));
  });

  it("warns when Kopia's policies differ from the rules, and fixes that after confirming", async () => {
    serve({ drift: [{ target: "global", missing: ["*.tmp"], extra: [] }] });
    axios.post.mockImplementation((url) =>
      Promise.resolve({ data: url === "/api/v1/exclusions/reconcile" ? { changes: [{}] } : { results: [] } }),
    );
    renderPage(<DriftNotice />);
    await waitFor(() => expect(screen.getByText("Kopia does not follow these rules yet.")).toBeInTheDocument());

    fireEvent.click(screen.getByText("Fix"));
    expect(axios.post).not.toHaveBeenCalledWith("/api/v1/exclusions/reconcile", expect.anything());
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions/reconcile", {}));
  });
});
