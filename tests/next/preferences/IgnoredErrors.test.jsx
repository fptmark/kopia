import React from "react";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { IgnoredErrors } from "../../../src/next/preferences/IgnoredErrors";

vi.mock("axios");

const rule = (id, source, pattern, extra = {}) => ({
  id,
  source,
  pattern,
  kind: "",
  created: "2026-10-23T10:00:00Z",
  hides: 0,
  ...extra,
});

function serve({ rules, sources }) {
  axios.get.mockImplementation((url) => {
    if (url === "/api/v1/ignored-errors") {
      return Promise.resolve({ data: { rules } });
    }
    if (url === "/api/v1/exclusions") {
      return Promise.resolve({ data: { sources, rules: [], removed: [], drift: [], imported: true } });
    }
    return Promise.resolve({ data: {} });
  });
}

describe("IgnoredErrors page", () => {
  beforeEach(() => {
    axios.get.mockReset();
    axios.post.mockReset().mockResolvedValue({ data: {} });
    axios.delete.mockReset().mockResolvedValue({ data: {} });
  });

  it("shows the existing rules, including a pattern's scope", async () => {
    serve({
      rules: [
        rule("g1", "", "*.log", { kind: "permission", hides: 3 }),
        rule("s1", "/Users/me", "/Notes/private.db"),
      ],
      sources: [{ path: "/Users/me" }],
    });
    render(<IgnoredErrors />);

    await waitFor(() => expect(screen.getByText("*.log")).toBeInTheDocument());
    expect(screen.getByText("/Notes/private.db")).toBeInTheDocument();
    expect(screen.getByText("*.log").closest("tr")).toHaveTextContent("permission denied");
    expect(screen.getByText("/Notes/private.db").closest("tr")).toHaveTextContent("any");
  });

  it("adds a rule with a pattern, a kind and an expiry, then reloads the list", async () => {
    serve({ rules: [], sources: [{ path: "/Users/me" }] });
    render(<IgnoredErrors />);
    await waitFor(() => expect(screen.getByLabelText("Pattern")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Source"), { target: { value: "/Users/me" } });
    fireEvent.change(screen.getByLabelText("Pattern"), { target: { value: "/Library/Caches/plugin.cache" } });
    expect(screen.getByTestId("pattern-hint")).toHaveTextContent("From the source root");

    fireEvent.change(screen.getByLabelText("Error kind"), { target: { value: "busy" } });
    fireEvent.change(screen.getByLabelText("Ignore for"), { target: { value: "30" } });
    fireEvent.click(screen.getByText("Add rule"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/ignored-errors", {
        source: "/Users/me",
        pattern: "/Library/Caches/plugin.cache",
        kind: "busy",
        expiresDays: 30,
      }),
    );
    // reloads after adding
    await waitFor(() => expect(axios.get.mock.calls.filter((c) => c[0] === "/api/v1/ignored-errors")).toHaveLength(2));
  });

  it("removes a rule", async () => {
    serve({ rules: [rule("g1", "", "*.log")], sources: [] });
    render(<IgnoredErrors />);
    await waitFor(() => expect(screen.getByText("*.log")).toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: "Remove the rule for *.log" }));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/ignored-errors/g1"));
  });
});
