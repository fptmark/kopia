import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { MemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { PairTemplates } from "../../../src/next/policy/PairTemplates";
import { bucketTemplate, hasTemplate, pairCandidates, sameTemplate } from "../../../src/next/templates";

vi.mock("axios");

const pair = (states) => ({
  templates: [
    { level: "global", key: "", exists: true, applied: states.global },
    { level: "source", key: "/home", exists: states.sourceExists, applied: states.source },
    { level: "target", key: "default", exists: true, applied: states.target },
  ],
});

function renderPair(states) {
  axios.get.mockImplementation((url) =>
    Promise.resolve({
      data: url.startsWith("/api/v1/repos/default/policy-pairs?")
        ? pair(states)
        : url === "/api/v1/repos"
          ? { repos: [{ id: "default", displayName: "NAS" }] }
          : {},
    }),
  );
  render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <MemoryRouter>
        <PairTemplates source="/home" repoId="default" />
      </MemoryRouter>
    </UIPreferencesContext.Provider>,
  );
}

const rowOf = (name) => screen.getAllByText(name)[0].closest("tr");

describe("a source on a target: its templates, by name", () => {
  beforeEach(() => {
    axios.get.mockReset();
    axios.put.mockReset().mockResolvedValue({ data: {} });
    axios.post.mockReset().mockResolvedValue({ data: {} });
  });

  it("says which templates are in use, available, or not created yet", async () => {
    renderPair({ global: true, source: false, sourceExists: false, target: false });
    await waitFor(() => expect(rowOf("Global")).toBeInTheDocument());

    expect(within(rowOf("Global")).getByText("Always used")).toBeInTheDocument();
    expect(within(rowOf("Global")).queryByText("Remove")).not.toBeInTheDocument();
    expect(within(rowOf("Source /home")).getByText("Not created")).toBeInTheDocument();
    expect(within(rowOf("Target NAS")).getByText("Not used")).toBeInTheDocument();
  });

  it("adds an unused template, keeping the ones already used", async () => {
    renderPair({ global: true, source: false, sourceExists: true, target: false });
    await waitFor(() => expect(rowOf("Target NAS")).toBeInTheDocument());

    fireEvent.click(within(rowOf("Target NAS")).getByText("Add"));
    await waitFor(() =>
      expect(axios.put).toHaveBeenCalledWith("/api/v1/repos/default/policy-pairs/templates", {
        source: "/home",
        templates: [
          { level: "global", key: "" },
          { level: "target", key: "default" },
        ],
      }),
    );
  });

  it("removes one template after confirming, leaving the others", async () => {
    renderPair({ global: true, source: true, sourceExists: true, target: false });
    await waitFor(() => expect(rowOf("Source /home")).toBeInTheDocument());

    fireEvent.click(within(rowOf("Source /home")).getByText("Remove"));
    await waitFor(() => expect(screen.getByText(/stops applying here/)).toBeInTheDocument());
    expect(axios.put).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() =>
      expect(axios.put).toHaveBeenCalledWith("/api/v1/repos/default/policy-pairs/templates", {
        source: "/home",
        templates: [{ level: "global", key: "" }],
      }),
    );
  });

  it("creates a missing template and adds it in one step", async () => {
    renderPair({ global: true, source: false, sourceExists: false, target: false });
    await waitFor(() => expect(rowOf("Source /home")).toBeInTheDocument());

    fireEvent.click(within(rowOf("Source /home")).getByText("Create and add"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/policy-templates?level=source&key=%2Fhome", {}),
    );
    await waitFor(() => expect(axios.put).toHaveBeenCalled());
  });
});

describe("template names", () => {
  it("names a pair's candidates and compares templates by level and key", () => {
    const c = pairCandidates("/home", "nas");
    expect(c).toEqual([
      { level: "global", key: "" },
      { level: "source", key: "/home" },
      { level: "target", key: "nas" },
    ]);
    expect(sameTemplate({ level: "global" }, { level: "global", key: "" })).toBe(true);
    expect(hasTemplate(c, { level: "source", key: "/other" })).toBe(false);
  });

  it("reads which template's bucket a rule sits in", () => {
    expect(bucketTemplate({ source: "", repoId: "" })).toEqual({ level: "global", key: "" });
    expect(bucketTemplate({ source: "/home", repoId: "" })).toEqual({ level: "source", key: "/home" });
    expect(bucketTemplate({ source: "", repoId: "nas" })).toEqual({ level: "target", key: "nas" });
    expect(bucketTemplate({ source: "/home", repoId: "nas" })).toBeNull();
  });
});
