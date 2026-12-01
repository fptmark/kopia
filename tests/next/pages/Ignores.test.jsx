import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { Ignores } from "../../../src/next/pages/Ignores";

vi.mock("axios");

const exclRule = (id, source, pattern, extra = {}) => ({
  id,
  source,
  pattern,
  addedBy: "manual",
  addedAt: "2026-10-22T10:00:00Z",
  ...extra,
});

const ignRule = (id, source, pattern, extra = {}) => ({
  id,
  source,
  pattern,
  kind: "",
  created: "2026-10-22T10:00:00Z",
  hides: 0,
  ...extra,
});

const exclusions = (over = {}) => ({
  imported: true,
  rules: [exclRule("g1", "", "node_modules/")],
  removed: [],
  sources: [{ path: "/Users/me", host: "h", userName: "u", ownRules: 0, netRules: 1, inSync: true }],
  drift: [],
  ...over,
});

function serve({ excl = exclusions(), ign = [] } = {}, handlers = {}) {
  axios.get.mockImplementation((url) => {
    if (handlers[url]) {
      return handlers[url]();
    }
    if (url === "/api/v1/ignored-errors") {
      return Promise.resolve({ data: { rules: ign } });
    }
    return Promise.resolve({ data: excl });
  });
}

function overlapEmpty() {
  return { redundant: [], inert: [], makesRedundant: [], wouldMakeInert: [] };
}

const renderPage = () => {
  const router = createMemoryRouter([{ path: "*", element: <Ignores /> }]);
  return render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

describe("Ignores page", () => {
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    axios.get.mockReset();
    axios.post.mockReset();
    axios.delete.mockReset();
    axios.put.mockReset();
  });

  it("shows both mechanisms' global rules in one table", async () => {
    serve({
      excl: exclusions(),
      ign: [ignRule("i1", "", "*.log", { kind: "permission" })],
    });
    renderPage();

    await waitFor(() => expect(screen.getByText("node_modules/")).toBeInTheDocument());
    expect(screen.getByText("*.log")).toBeInTheDocument();
    expect(screen.getByText("node_modules/").closest("tr")).toHaveTextContent("Excluded");
    expect(screen.getByText("*.log").closest("tr")).toHaveTextContent("Errors ignored");
    expect(screen.getByText("*.log").closest("tr")).toHaveTextContent("permission denied");
    expect(screen.getByTestId("tab-global")).toHaveTextContent("2");
  });

  it("adds an Exclude rule from the shared form", async () => {
    serve();
    axios.post.mockResolvedValue({ data: { added: [{ id: "n" }], existing: [], changes: [] } });
    renderPage();
    await waitFor(() => expect(screen.getByLabelText("Pattern")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Pattern"), { target: { value: "*.tmp" } });
    fireEvent.click(screen.getByText("Add rule"));

    await waitFor(() => expect(screen.getByText(/Added \*\.tmp/)).toBeInTheDocument());
    expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions", {
      rules: [{ source: "", pattern: "*.tmp" }],
      addedBy: "manual",
    });
  });

  it("adds an Ignore rule from the shared form, with its own kind and expiry", async () => {
    serve();
    axios.post.mockImplementation((url, body) => {
      if (url === "/api/v1/rules/overlap") {
        return Promise.resolve({ data: overlapEmpty() });
      }
      return Promise.resolve({ data: { id: "i9", ...body } });
    });
    renderPage();
    await waitFor(() => expect(screen.getByLabelText("Pattern")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Ignore errors"));
    fireEvent.change(screen.getByLabelText("Pattern"), { target: { value: "/Library/Caches/plugin.cache" } });
    fireEvent.change(screen.getByLabelText("Error kind"), { target: { value: "busy" } });
    fireEvent.change(screen.getByLabelText("Ignore for"), { target: { value: "30" } });
    fireEvent.click(screen.getByText("Add rule"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/ignored-errors", {
        source: "",
        pattern: "/Library/Caches/plugin.cache",
        kind: "busy",
        expiresDays: 30,
      }),
    );
    await waitFor(() => expect(screen.getByText(/Added \/Library\/Caches\/plugin.cache/)).toBeInTheDocument());
  });

  it("blocks adding a pattern an existing rule of the same mechanism already reaches", async () => {
    serve({ excl: exclusions({ rules: [exclRule("g1", "", "/Lib/")] }) });
    axios.post.mockImplementation((url) => {
      if (url === "/api/v1/rules/overlap") {
        return Promise.resolve({ data: { ...overlapEmpty(), redundant: [{ id: "g1", pattern: "/Lib/", mechanism: "exclude" }] } });
      }
      return Promise.resolve({ data: {} });
    });
    renderPage();
    await waitFor(() => expect(screen.getByLabelText("Pattern")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Pattern"), { target: { value: "/Lib/Apps" } });
    await vi.advanceTimersByTimeAsync(500);

    await waitFor(() => expect(screen.getByTestId("overlap-redundant")).toHaveTextContent("/Lib/"));
    expect(screen.getByText("Add rule")).toBeDisabled();
  });

  it("notes, but does not block, an Ignore rule under a broader Exclude", async () => {
    serve({ excl: exclusions({ rules: [exclRule("g1", "", "/Lib/")] }) });
    axios.post.mockImplementation((url) => {
      if (url === "/api/v1/rules/overlap") {
        return Promise.resolve({ data: { ...overlapEmpty(), inert: [{ id: "g1", pattern: "/Lib/", mechanism: "exclude" }] } });
      }
      return Promise.resolve({ data: {} });
    });
    renderPage();
    await waitFor(() => expect(screen.getByLabelText("Pattern")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Ignore errors"));
    fireEvent.change(screen.getByLabelText("Pattern"), { target: { value: "/Lib/App/x" } });
    await vi.advanceTimersByTimeAsync(500);

    await waitFor(() => expect(screen.getByTestId("overlap-inert")).toHaveTextContent("/Lib/"));
    expect(screen.getByText("Add rule")).not.toBeDisabled();
  });

  it("offers to remove a rule the candidate would make redundant", async () => {
    serve({ excl: exclusions({ rules: [exclRule("g1", "", "/Lib/", {})] }) });
    axios.post.mockImplementation((url) => {
      if (url === "/api/v1/rules/overlap") {
        return Promise.resolve({
          data: { ...overlapEmpty(), makesRedundant: [{ id: "g2", pattern: "/Lib/Apps", mechanism: "exclude" }] },
        });
      }
      return Promise.resolve({ data: { added: [{ id: "n" }], existing: [], changes: [] } });
    });
    axios.delete.mockResolvedValue({ data: {} });
    renderPage();
    await waitFor(() => expect(screen.getByLabelText("Pattern")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Pattern"), { target: { value: "/Lib/" } });
    await vi.advanceTimersByTimeAsync(500);

    await waitFor(() => expect(screen.getByTestId("overlap-affects")).toHaveTextContent("/Lib/Apps"));
    fireEvent.click(screen.getByText("Remove it"));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/exclusions/g2"));
  });

  it("edits a rule's pattern in place", async () => {
    serve({ excl: exclusions({ rules: [exclRule("g1", "", "/old")] }) });
    axios.post.mockResolvedValue({ data: overlapEmpty() });
    axios.put.mockResolvedValue({ data: { rule: { id: "g1", pattern: "/new" }, changes: [] } });
    renderPage();
    await waitFor(() => expect(screen.getByText("/old")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Edit /old"));
    const dialog = screen.getByTestId("edit-rule-dialog");
    fireEvent.change(within(dialog).getByLabelText("Pattern"), { target: { value: "/new" } });
    await vi.advanceTimersByTimeAsync(500);
    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() => expect(axios.put).toHaveBeenCalledWith("/api/v1/exclusions/g1", { pattern: "/new" }));
  });

  it("edits an Ignore rule's pattern, kind and expiry in place, excluding itself from its own overlap check", async () => {
    serve({ ign: [ignRule("i1", "", "/old", { kind: "permission" })] });
    let overlapCall = null;
    axios.post.mockImplementation((url, body) => {
      if (url === "/api/v1/rules/overlap") {
        overlapCall = body;
        return Promise.resolve({ data: overlapEmpty() });
      }
      return Promise.resolve({ data: {} });
    });
    axios.put.mockResolvedValue({ data: { id: "i1", pattern: "/new" } });
    renderPage();
    await waitFor(() => expect(screen.getByText("/old")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Edit /old"));
    const dialog = screen.getByTestId("edit-rule-dialog");
    fireEvent.change(within(dialog).getByLabelText("Pattern"), { target: { value: "/new" } });
    await vi.advanceTimersByTimeAsync(500);
    await waitFor(() => expect(overlapCall).toMatchObject({ excludeId: "i1", mechanism: "ignore" }));

    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() =>
      expect(axios.put).toHaveBeenCalledWith("/api/v1/ignored-errors/i1", { pattern: "/new", kind: "permission", expiresDays: 0 }),
    );
  });

  it("switches a rule from Exclude to Ignore errors: adds the new rule, then removes the old one", async () => {
    serve({ excl: exclusions({ rules: [exclRule("g1", "", "/old")] }) });
    axios.post.mockImplementation((url) => {
      if (url === "/api/v1/rules/overlap") {
        return Promise.resolve({ data: overlapEmpty() });
      }
      return Promise.resolve({ data: { id: "i9" } });
    });
    axios.delete.mockResolvedValue({ data: {} });
    renderPage();
    await waitFor(() => expect(screen.getByText("/old")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Edit /old"));
    const dialog = screen.getByTestId("edit-rule-dialog");
    fireEvent.click(within(dialog).getByLabelText("Ignore errors"));
    fireEvent.change(within(dialog).getByLabelText("Error kind"), { target: { value: "busy" } });
    fireEvent.change(within(dialog).getByLabelText("Ignore for"), { target: { value: "30" } });
    await vi.advanceTimersByTimeAsync(500);

    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/ignored-errors", {
        source: "",
        pattern: "/old",
        kind: "busy",
        expiresDays: 30,
      }),
    );
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/exclusions/g1"));
    await waitFor(() => expect(screen.getByText("Saved /old.")).toBeInTheDocument());
  });

  it("switches a rule from Ignore errors to Exclude", async () => {
    serve({ ign: [ignRule("i1", "", "/old", { kind: "permission" })] });
    axios.post.mockImplementation((url) => {
      if (url === "/api/v1/rules/overlap") {
        return Promise.resolve({ data: overlapEmpty() });
      }
      return Promise.resolve({ data: { added: [{ id: "g9" }], existing: [], changes: [] } });
    });
    axios.delete.mockResolvedValue({ data: {} });
    renderPage();
    await waitFor(() => expect(screen.getByText("/old")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Edit /old"));
    const dialog = screen.getByTestId("edit-rule-dialog");
    fireEvent.click(within(dialog).getByLabelText("Exclude"));
    await vi.advanceTimersByTimeAsync(500);

    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions", {
        rules: [{ source: "", pattern: "/old" }],
        addedBy: "manual",
      }),
    );
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/ignored-errors/i1"));
  });

  it("reports a switch as a warning, not a failure, when the new rule is added but the old one can't be removed", async () => {
    serve({ excl: exclusions({ rules: [exclRule("g1", "", "/old")] }) });
    axios.post.mockImplementation((url) => {
      if (url === "/api/v1/rules/overlap") {
        return Promise.resolve({ data: overlapEmpty() });
      }
      return Promise.resolve({ data: { id: "i9" } });
    });
    axios.delete.mockRejectedValue(new Error("locked"));
    renderPage();
    await waitFor(() => expect(screen.getByText("/old")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Edit /old"));
    const dialog = screen.getByTestId("edit-rule-dialog");
    fireEvent.click(within(dialog).getByLabelText("Ignore errors"));
    await vi.advanceTimersByTimeAsync(500);

    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() => expect(screen.getByText(/could not be removed and is still in place/)).toBeInTheDocument());
    expect(screen.queryByTestId("edit-rule-dialog")).not.toBeInTheDocument();
  });

  it("removes a rule of either mechanism after confirming", async () => {
    serve({ ign: [ignRule("i1", "", "*.log")] });
    axios.post.mockResolvedValue({ data: overlapEmpty() });
    axios.delete.mockResolvedValue({ data: {} });
    renderPage();
    await waitFor(() => expect(screen.getByText("*.log")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Remove *.log"));
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/ignored-errors/i1"));
  });

  it("keeps Net rules and Removed exclude-only, with a note why", async () => {
    serve();
    renderPage();
    await waitFor(() => expect(screen.getByText("node_modules/")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("tab-net"));
    expect(screen.getByText(/never written into Kopia's policy/)).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("tab-removed"));
    expect(screen.getByText(/doesn't keep a record of it/)).toBeInTheDocument();
  });
});
