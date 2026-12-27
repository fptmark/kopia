import React from "react";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter, useLocation } from "react-router";
import { AddSourceDialog } from "../../../src/next/sources/AddSourceDialog";

vi.mock("axios");

const onAdded = vi.fn();
const onClose = vi.fn();

function Where() {
  const l = useLocation();
  return <div data-testid="where">{l.pathname + l.search}</div>;
}

const renderDialog = () =>
  render(
    <RouterProvider
      router={createMemoryRouter([
        { path: "/", element: <AddSourceDialog onClose={onClose} onAdded={onAdded} /> },
        { path: "/policies/template", element: <Where /> },
      ])}
    />,
  );

const serve = (templates = []) => {
  axios.get.mockReset().mockImplementation((url) => {
    if (url === "/api/v1/repos") {
      return Promise.resolve({ data: { repos: [{ id: "default", displayName: "Default", connected: true }] } });
    }
    if (url.startsWith("/api/v1/policy-templates/list")) {
      return Promise.resolve({ data: { templates } });
    }
    if (url.startsWith("/api/v1/tasks/")) {
      return Promise.resolve({
        data: {
          id: "e1",
          status: "SUCCESS",
          endTime: "2026-10-23T10:00:00Z",
          counters: { Bytes: { value: 5e9 }, Files: { value: 1200 }, "Excluded Files": { value: 30 } },
        },
      });
    }
    return Promise.reject(new Error(url));
  });
  axios.post.mockReset().mockImplementation((url) => {
    if (url.endsWith("/paths/resolve")) {
      return Promise.resolve({ data: { source: { host: "mac", userName: "me", path: "/Users/me/Docs" } } });
    }
    if (url.endsWith("/estimate")) {
      return Promise.resolve({ data: { id: "e1" } });
    }
    return Promise.resolve({ data: {} });
  });
};

const typePath = async () => {
  fireEvent.change(screen.getByTestId("control-path"), { target: { value: "~/Docs" } });
  await waitFor(() => expect(screen.getByText("Resolved to /Users/me/Docs")).toBeInTheDocument());
  await waitFor(() => expect(screen.getByTestId("template-choices")).toBeInTheDocument());
};

describe("AddSourceDialog", () => {
  beforeEach(() => {
    onAdded.mockReset();
    onClose.mockReset();
    serve();
  });

  it("keeps Add and Estimate muted until the path resolves", async () => {
    renderDialog();
    expect(screen.getByTestId("add-source")).toBeDisabled();
    expect(screen.getByTestId("estimate-now")).toBeDisabled();
    await typePath();
    expect(screen.getByTestId("add-source")).toBeEnabled();
    expect(screen.getByTestId("estimate-now")).toBeEnabled();
  });

  it("estimates the folder and shows the counts", async () => {
    renderDialog();
    await typePath();
    fireEvent.click(screen.getByTestId("estimate-now"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith(expect.stringContaining("/estimate"), {
        root: "/Users/me/Docs",
        maxExamplesPerBucket: 10,
      }),
    );
    await waitFor(() => expect(screen.getByTestId("estimate-result")).toHaveTextContent("1,200"));
    expect(screen.getByTestId("estimate-result")).toHaveTextContent("5 GB");
  });

  it("adds the source with a blank Source template, then hands over its path", async () => {
    renderDialog();
    await typePath();
    fireEvent.click(screen.getByTestId("add-source"));

    await waitFor(() => expect(onAdded).toHaveBeenCalledWith("/Users/me/Docs"));
    expect(axios.post).toHaveBeenCalledWith(expect.stringContaining("/sources/remember"), { path: "/Users/me/Docs" });
    expect(axios.post).toHaveBeenCalledWith("/api/v1/policy-templates?level=source&key=%2FUsers%2Fme%2FDocs", {});
  });

  it("creates no template when it is unticked, and copies one when asked", async () => {
    serve([{ level: "source", key: "/Users/me/Other" }]);
    renderDialog();
    await typePath();
    fireEvent.click(screen.getByTestId("template-use-source:/Users/me/Docs"));
    fireEvent.click(screen.getByTestId("add-source"));
    await waitFor(() => expect(onAdded).toHaveBeenCalled());
    expect(axios.post).not.toHaveBeenCalledWith(expect.stringContaining("/policy-templates?"), expect.anything());

    onAdded.mockReset();
    fireEvent.click(screen.getByTestId("template-use-source:/Users/me/Docs"));
    fireEvent.click(screen.getByLabelText("Copy from"));
    fireEvent.click(screen.getByTestId("add-source"));
    await waitFor(() => expect(onAdded).toHaveBeenCalled());
    expect(axios.post).toHaveBeenCalledWith(
      "/api/v1/policy-templates?level=source&key=%2FUsers%2Fme%2FDocs&copyFrom=%2FUsers%2Fme%2FOther",
      {},
    );
  });

  it("opens the template page instead when asked to edit it", async () => {
    renderDialog();
    await typePath();
    fireEvent.click(screen.getByTestId("edit-after"));
    fireEvent.click(screen.getByTestId("add-source"));
    await waitFor(() =>
      expect(screen.getByTestId("where")).toHaveTextContent("/policies/template?level=source&key=%2FUsers%2Fme%2FDocs"),
    );
    expect(onAdded).not.toHaveBeenCalled();
  });
});
