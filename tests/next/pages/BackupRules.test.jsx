import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { BackupRules } from "../../../src/next/pages/BackupRules";

vi.mock("axios");

const rule = (id, pattern, extra = {}) => ({ id, source: "", pattern, type: "exclude", order: 0, ...extra });

const exclusions = (over = {}) => ({ imported: true, rules: [], removed: [], sources: [], drift: [], ...over });

function serve(data) {
  axios.get.mockImplementation((url) => {
    if (url === "/api/v1/sources-all") {
      return Promise.resolve({
        data: {
          sources: [
            {
              source: { userName: "me", host: "mac", path: "/Users/me" },
              repos: [{ repoId: "default", displayName: "NAS" }],
            },
          ],
        },
      });
    }
    if (url === "/api/v1/exclusions/respect-upstream") {
      return Promise.resolve({ data: { respectsUpstream: true } });
    }
    return Promise.resolve({ data: exclusions(data) });
  });
}

const renderPage = () => {
  const router = createMemoryRouter([{ path: "*", element: <BackupRules /> }]);
  return render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

const rowOf = (pattern) => screen.getByText(pattern, { selector: "td *" }).closest("tr");
const shown = (pattern) => waitFor(() => expect(rowOf(pattern)).toBeInTheDocument());

const type = (label, value) => fireEvent.change(screen.getByLabelText(label), { target: { value } });

describe("Backup Rules page", () => {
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

  it("lists a source's own rules on the Source tab", async () => {
    serve({
      rules: [rule("g1", "node_modules/"), rule("i1", "/Library/x", { type: "ignore", source: "/Users/me" })],
    });
    renderPage();
    await shown("node_modules/");

    fireEvent.click(screen.getByTestId("tab-source"));
    await shown("/Library/x");
    expect(screen.queryByText("node_modules/")).not.toBeInTheDocument();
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

  it("removes a rule only after confirming", async () => {
    serve({ rules: [rule("i1", "*.lock", { type: "ignore" })] });
    renderPage();
    await shown("*.lock");

    fireEvent.click(screen.getByText("Remove"));
    expect(axios.delete).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/exclusions/i1"));
  });

  it("moves a rule within its list, whose ends cannot move further", async () => {
    serve({ rules: [rule("g2", "second", { order: 1 }), rule("g1", "first")] });
    renderPage();
    await shown("first");

    expect(screen.getByLabelText("Move first up")).toBeDisabled();
    expect(screen.getByLabelText("Move second down")).toBeDisabled();
    fireEvent.click(screen.getByLabelText("Move second up"));
    await waitFor(() => expect(axios.put).toHaveBeenCalledWith("/api/v1/exclusions/g2/move", { direction: "up" }));
  });

  it("restores a removed rule", async () => {
    serve({ removed: [rule("r1", "old.iso", { removedAt: "2026-10-22T10:00:00Z" })] });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("tab-removed")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("tab-removed"));
    fireEvent.click(screen.getByText("Restore"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions/r1/restore", {}));
  });

  it("warns when Kopia's policies differ from the rules, and fixes that after confirming", async () => {
    serve({ drift: [{ target: "global", missing: ["*.tmp"], extra: [] }] });
    axios.post.mockImplementation((url) =>
      Promise.resolve({ data: url === "/api/v1/exclusions/reconcile" ? { changes: [{}] } : { results: [] } }),
    );
    renderPage();
    await waitFor(() => expect(screen.getByText("Kopia does not follow these rules yet.")).toBeInTheDocument());

    fireEvent.click(screen.getByText("Fix"));
    expect(axios.post).not.toHaveBeenCalledWith("/api/v1/exclusions/reconcile", expect.anything());
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions/reconcile", {}));
  });
});
