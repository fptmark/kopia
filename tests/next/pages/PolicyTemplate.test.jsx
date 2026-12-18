import React from "react";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { createMemoryRouter, RouterProvider } from "react-router";
import axios from "axios";
import { PolicyTemplate } from "../../../src/next/pages/PolicyTemplate";

vi.mock("axios");

const repos = { repos: [{ id: "default", displayName: "NAS" }] };

function mock(targets, rules = []) {
  axios.get.mockImplementation((url) => {
    if (url === "/api/v1/exclusions") {
      return Promise.resolve({ data: { rules, removed: [], drift: [] } });
    }
    if (url.startsWith("/api/v1/policy-templates")) {
      return Promise.resolve({ data: { policy: { retention: { keepDaily: 5 } }, targets } });
    }
    return Promise.resolve({ data: url.includes("/repos") && !url.includes("algorithms") ? repos : {} });
  });
}

function renderAt(search) {
  const router = createMemoryRouter([{ path: "/policies/template", element: <PolicyTemplate /> }], {
    initialEntries: ["/policies/template" + search],
  });
  render(<RouterProvider router={router} />);
}

const daily = () => screen.getByTestId("policy-retention.keepDaily").querySelector("input");

describe("Policy template page", () => {
  beforeEach(() => {
    axios.get.mockReset();
    axios.put.mockReset().mockResolvedValue({ data: {} });
    axios.post.mockReset().mockResolvedValue({ data: { results: [{ source: "/Users/me", repoId: "default" }] } });
  });

  it("has to be saved before it can be propagated, and says where it will go", async () => {
    mock([{ source: "/Users/me", repoId: "default" }]);
    renderAt("?level=global");
    await waitFor(() => expect(daily()).toHaveValue(5));

    fireEvent.change(daily(), { target: { value: "7" } });
    expect(screen.getByTestId("propagate")).toBeDisabled();

    fireEvent.click(screen.getByTestId("button-save"));
    await waitFor(() => expect(screen.getByTestId("propagate")).toBeEnabled());
    expect(axios.put).toHaveBeenCalledWith("/api/v1/policy-templates?level=global&key=", {
      retention: { keepDaily: 7 },
    });

    fireEvent.click(screen.getByTestId("propagate"));
    await waitFor(() => expect(screen.getByText(/overwritten there/)).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() => expect(screen.getByTestId("propagate-results")).toHaveTextContent("/Users/me on NAS: updated"));
    expect(axios.post).toHaveBeenCalledWith("/api/v1/policy-templates/propagate", { level: "global", key: "" });
  });

  it("offers nothing to propagate when no policy uses the template", async () => {
    mock([]);
    renderAt("?level=target&key=default");
    await waitFor(() => expect(daily()).toHaveValue(5));

    fireEvent.click(screen.getByTestId("propagate"));
    await waitFor(() => expect(screen.getByText(/nothing to update/)).toBeInTheDocument());
    expect(screen.getByTestId("confirm")).toBeDisabled();
  });

  it("bolds the Rules tab only when that level has rules", async () => {
    mock([], [{ id: "r1", source: "", pattern: "node_modules/", type: "exclude", order: 0 }]);
    renderAt("?level=global");
    await waitFor(() => expect(screen.getByTestId("tab-rules")).toHaveClass("fw-semibold"));
  });

  it("leaves the Rules tab plain when the level has none of its own", async () => {
    mock([], [{ id: "r1", source: "", pattern: "node_modules/", type: "exclude", order: 0 }]);
    renderAt("?level=target&key=default");
    await waitFor(() => expect(daily()).toHaveValue(5));
    expect(screen.getByTestId("tab-rules")).not.toHaveClass("fw-semibold");
  });

  it("never lets the Global template be deleted", async () => {
    mock([]);
    renderAt("?level=global");
    await waitFor(() => expect(daily()).toHaveValue(5));
    expect(screen.getByTestId("delete-template")).toBeDisabled();
  });

  it("deletes a Source template after saying how many policies lose it", async () => {
    axios.delete.mockReset().mockResolvedValue({ data: { pairsUpdated: 1 } });
    mock([{ source: "/home", repoId: "default" }]);
    renderAt("?level=source&key=%2Fhome");
    await waitFor(() => expect(daily()).toHaveValue(5));

    fireEvent.click(screen.getByTestId("delete-template"));
    await waitFor(() => expect(screen.getByText(/taken off the 1 policy using it/)).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/policy-templates?level=source&key=%2Fhome"));
  });
});
