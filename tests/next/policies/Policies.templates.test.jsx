import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter, useLocation } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { Policies } from "../../../src/next/pages/Policies";

vi.mock("axios");

const prefs = { pageSize: 25, bytesStringBase2: false };
const home = { host: "mac", userName: "me", path: "/home" };
const data = "/api/v1";

const templates = [
  { level: "global", key: "", pairs: [{ source: "/home", repoId: "default" }] },
  { level: "source", key: "/home", pairs: [{ source: "/home", repoId: "default" }] },
  { level: "target", key: "default", pairs: [] },
];

function Where() {
  const l = useLocation();
  return <div data-testid="where">{l.pathname + l.search}</div>;
}

function mockApi({ applied }) {
  axios.get.mockImplementation((url) => {
    const respond = (d) => Promise.resolve({ data: d });
    if (url === data + "/policy-templates/list") {
      return respond({ templates });
    }
    if (url === data + "/policy-pairs/list") {
      return respond({ pairs: [{ source: "/home", repoId: "default", templates: applied }] });
    }
    if (url.startsWith(data + "/policy-templates?")) {
      return respond({ policy: { retention: { keepDaily: 5 } }, targets: [] });
    }
    if (url === data + "/exclusions") {
      return respond({ rules: [{ id: "r1", source: "/home", pattern: "*.tmp" }], removed: [], drift: [] });
    }
    if (url === data + "/repos") {
      return respond({ repos: [{ id: "default", displayName: "NAS" }] });
    }
    if (url === data + "/sources-all") {
      return respond({ sources: [{ source: home, repos: [{ repoId: "default" }] }] });
    }
    if (url === data + "/policies") {
      return respond({ policies: [] });
    }
    return respond({ localUsername: "me", localHost: "mac", sources: [] });
  });
}

function renderPolicies() {
  const router = createMemoryRouter(
    [
      { path: "/policies", element: <Policies /> },
      { path: "*", element: <Where /> },
    ],
    { initialEntries: ["/policies"] },
  );
  render(
    <UIPreferencesContext.Provider value={prefs}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
}

describe("Policies page: templates and source/target policies", () => {
  beforeEach(() => {
    axios.get.mockReset();
    axios.post.mockReset().mockResolvedValue({ data: {} });
    axios.put.mockReset().mockResolvedValue({ data: { ruleChanges: [], policyFields: [] } });
    axios.delete.mockReset().mockResolvedValue({ data: { pairsUpdated: 0 } });
  });

  it("lists the Global, Source and Target templates, and never lets Global be deleted", async () => {
    mockApi({ applied: [] });
    renderPolicies();

    const table = (await screen.findByLabelText("templates")).closest("table") ?? screen.getByLabelText("templates");
    await waitFor(() => expect(within(table).getAllByTestId("template-link")).toHaveLength(3));
    expect(within(table).getByText("Global (every source on every target)")).toBeInTheDocument();
    expect(within(table).getByText("/home")).toBeInTheDocument();
    expect(within(table).getByText("NAS")).toBeInTheDocument();

    expect(screen.getByTestId("delete-template-global")).toBeDisabled();
    expect(screen.getByTestId("delete-template-source")).toBeEnabled();
    // what a template sets is shown on its row, rules included
    expect(within(within(table).getByText("/home").closest("tr")).getByText("Rules")).toBeInTheDocument();
  });

  it("deletes a Source template after saying which policies lose it", async () => {
    mockApi({ applied: [{ level: "source", key: "/home" }] });
    renderPolicies();

    await waitFor(() => expect(screen.getByTestId("delete-template-source")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("delete-template-source"));
    await waitFor(() => expect(screen.getByText(/taken off these policies/)).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith(data + "/policy-templates?level=source&key=%2Fhome"));
  });

  it("shows each source on a target with the templates it uses", async () => {
    mockApi({
      applied: [
        { level: "global", key: "" },
        { level: "source", key: "/home" },
      ],
    });
    renderPolicies();

    const row = (await screen.findByTestId("pair-link")).closest("tr");
    const chips = within(row).getByTestId("template-chips");
    expect(within(chips).getByText("Global")).toBeInTheDocument();
    expect(within(chips).getByText("Source /home")).toBeInTheDocument();
    expect(within(row).getByText("NAS")).toBeInTheDocument();
  });

  it("creates a source and target policy from chosen templates, then opens it", async () => {
    mockApi({ applied: [] });
    renderPolicies();

    await waitFor(() => expect(screen.getByTestId("new-pair")).toBeEnabled());
    fireEvent.click(screen.getByTestId("new-pair"));
    await waitFor(() => expect(screen.getByLabelText("Target")).toBeInTheDocument());

    // every template that exists starts ticked; Target is unticked here
    fireEvent.click(screen.getByLabelText("Target NAS"));
    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() =>
      expect(axios.put).toHaveBeenCalledWith(data + "/repos/default/policy-pairs/templates", {
        source: "/home",
        templates: [
          { level: "global", key: "" },
          { level: "source", key: "/home" },
        ],
      }),
    );
    // already on that target: nothing is assigned again
    expect(axios.post).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/policies/edit"));
    expect(screen.getByTestId("where")).toHaveTextContent("section=templates");
  });

  it("creates an empty template for a target that has none, then opens it", async () => {
    templates.pop(); // no Target template yet
    mockApi({ applied: [] });
    renderPolicies();

    await waitFor(() => expect(screen.getByTestId("add-target-template")).toBeEnabled());
    fireEvent.click(screen.getByTestId("add-target-template"));
    await waitFor(() => expect(screen.getByLabelText("Target")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith(data + "/policy-templates?level=target&key=default", {}),
    );
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/policies/template?level=target"));
    templates.push({ level: "target", key: "default", pairs: [] });
  });

  it("creates an empty template for a source that has none, then opens it", async () => {
    const saved = templates.splice(1, 1); // no Source template yet
    mockApi({ applied: [] });
    renderPolicies();

    await waitFor(() => expect(screen.getByTestId("add-source-template")).toBeEnabled());
    fireEvent.click(screen.getByTestId("add-source-template"));
    await waitFor(() => expect(screen.getByLabelText("Source")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith(data + "/policy-templates?level=source&key=%2Fhome", {}),
    );
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/policies/template?level=source"));
    templates.splice(1, 0, ...saved);
  });
});
