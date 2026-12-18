import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { MemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { PairTemplates } from "../../../src/next/policy/PairTemplates";
import { RuleOrigin } from "../../../src/next/policy/TemplateChips";
import { bucketTemplate, hasTemplate, pairCandidates, sameTemplate } from "../../../src/next/templates";

vi.mock("axios");

const pair = (states) => ({
  templates: [
    { level: "global", key: "", exists: true, applied: states.global },
    { level: "source", key: "/home", exists: states.sourceExists, applied: states.source },
    { level: "target", key: "default", exists: true, applied: states.target },
  ],
  fieldOrigins: {},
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
    axios.put.mockReset().mockResolvedValue({ data: { ruleChanges: [], policyFields: [] } });
    axios.post.mockReset().mockResolvedValue({ data: { ruleChanges: [], policyFields: [] } });
  });

  it("says which templates are in use, available, or not created yet", async () => {
    renderPair({ global: true, source: false, sourceExists: false, target: false });
    await waitFor(() => expect(rowOf("Global")).toBeInTheDocument());

    expect(within(rowOf("Global")).getByText("In use")).toBeInTheDocument();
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
    await waitFor(() => expect(screen.getByText(/anything set by hand stays/)).toBeInTheDocument());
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

  it("propagates only the templates picked", async () => {
    renderPair({ global: true, source: true, sourceExists: true, target: false });
    await waitFor(() => expect(screen.getByTestId("propagate-pair")).toBeEnabled());

    fireEvent.click(screen.getByTestId("propagate-pair"));
    await waitFor(() => expect(screen.getByText("Re-apply all")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Global"));
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/default/policy-pairs/propagate", {
        source: "/home",
        templates: [{ level: "source", key: "/home" }],
      }),
    );
  });
});

describe("template names and where a rule came from", () => {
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

  it("shows the template a rule came from, or manual", () => {
    render(
      <MemoryRouter>
        <RuleOrigin rule={{ templateLevel: "source", templateKey: "/home" }} repos={[]} />
        <RuleOrigin rule={{}} repos={[]} />
      </MemoryRouter>,
    );
    expect(screen.getByText("Source /home")).toBeInTheDocument();
    expect(screen.getByText("manual")).toBeInTheDocument();
  });
});
