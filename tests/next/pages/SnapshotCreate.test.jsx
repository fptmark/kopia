import React from "react";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { SnapshotCreate } from "../../../src/next/pages/SnapshotCreate";

vi.mock("axios");

const source = { userName: "me", host: "mac", path: "/Users/me" };

/** Routes every axios call this page makes by URL, so each test only overrides what it cares about. */
function mockApi({ repos = [{ id: "default", displayName: "Default" }] } = {}) {
  axios.get.mockImplementation((url) => {
    if (url.includes("/api/v1/repos")) {
      return Promise.resolve({ data: { repos } });
    }
    if (url.includes("/api/v1/repo/algorithms")) {
      return Promise.resolve({ data: {} });
    }
    if (url.includes("/api/v1/policy")) {
      return Promise.reject({ response: { status: 404 } });
    }
    return Promise.resolve({ data: {} });
  });
  axios.post.mockImplementation((url) => {
    if (url.includes("/paths/resolve")) {
      return Promise.resolve({ data: { source } });
    }
    if (url.includes("/policy/resolve")) {
      return Promise.resolve({ data: {} });
    }
    if (url.includes("/sources")) {
      return Promise.resolve({ data: {} });
    }
    return Promise.resolve({ data: {} });
  });
}

const renderPage = () => {
  const router = createMemoryRouter([{ path: "*", element: <SnapshotCreate /> }]);
  return render(<RouterProvider router={router} />);
};

const typePath = async () => {
  fireEvent.change(screen.getByTestId("control-path"), { target: { value: "/Users/me" } });
  await waitFor(() => expect(screen.getByTestId("snapshot-now")).not.toBeDisabled());
};

describe("SnapshotCreate page", () => {
  beforeEach(() => {
    axios.get.mockReset();
    axios.post.mockReset();
  });

  it("offers a Browse button beside the path, in the browser as well as the desktop app", () => {
    mockApi();
    renderPage();
    expect(screen.getByTitle("Browse for a directory")).toBeInTheDocument();
  });

  it("does not show a repo checklist with only one registered repo, and snapshots it directly", async () => {
    mockApi();
    renderPage();
    await typePath();

    fireEvent.click(screen.getByTestId("snapshot-now"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith(
        "/api/v1/repos/default/sources",
        expect.objectContaining({ path: "/Users/me", createSnapshot: true }),
      ),
    );
    expect(screen.queryByText("Repositories")).not.toBeInTheDocument();
  });

  it("shows a repo checklist, pre-checked for the default repo only, when more than one repo is registered", async () => {
    mockApi({
      repos: [
        { id: "default", displayName: "Default" },
        { id: "offsite", displayName: "Offsite" },
      ],
    });
    renderPage();
    await typePath();

    expect(screen.getByTestId("repo-check-default")).toBeChecked();
    expect(screen.getByTestId("repo-check-offsite")).not.toBeChecked();

    fireEvent.click(screen.getByTestId("snapshot-now"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith(
        "/api/v1/repos/default/sources",
        expect.objectContaining({ path: "/Users/me" }),
      ),
    );
    expect(axios.post).not.toHaveBeenCalledWith(
      expect.stringContaining("/api/v1/repos/offsite/sources"),
      expect.anything(),
    );
  });

  it("assigns to every checked repo when more than one is selected", async () => {
    mockApi({
      repos: [
        { id: "default", displayName: "Default" },
        { id: "offsite", displayName: "Offsite" },
      ],
    });
    renderPage();
    await typePath();

    fireEvent.click(screen.getByTestId("repo-check-offsite"));
    fireEvent.click(screen.getByTestId("snapshot-now"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith(
        expect.stringContaining("/api/v1/repos/offsite/sources"),
        expect.objectContaining({ path: "/Users/me" }),
      ),
    );
    expect(axios.post).toHaveBeenCalledWith(
      "/api/v1/repos/default/sources",
      expect.objectContaining({ path: "/Users/me" }),
    );
  });

  it("reports which repos failed when some succeed and some don't", async () => {
    mockApi({
      repos: [
        { id: "default", displayName: "Default" },
        { id: "offsite", displayName: "Offsite" },
      ],
    });
    axios.post.mockImplementation((url) => {
      if (url.includes("/paths/resolve")) {
        return Promise.resolve({ data: { source } });
      }
      if (url.includes("/policy/resolve")) {
        return Promise.resolve({ data: {} });
      }
      if (url.includes("/api/v1/repos/offsite/sources")) {
        return Promise.reject({ message: "unreachable" });
      }
      if (url.includes("/sources")) {
        return Promise.resolve({ data: {} });
      }
      return Promise.resolve({ data: {} });
    });
    renderPage();
    await typePath();

    fireEvent.click(screen.getByTestId("repo-check-offsite"));
    fireEvent.click(screen.getByTestId("snapshot-now"));

    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Started in 1 of 2 targets"));
    expect(screen.getByRole("alert")).toHaveTextContent("offsite");
  });

  it("saves the source without snapshotting it via the page's top-right Save button", async () => {
    mockApi();
    renderPage();
    await typePath();

    fireEvent.click(screen.getByTestId("button-save"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith(
        "/api/v1/repos/default/sources",
        expect.objectContaining({ path: "/Users/me", createSnapshot: false }),
      ),
    );
  });

  it("resolves the path against a connected repo when the legacy default one is disconnected", async () => {
    mockApi({
      repos: [
        { id: "default", displayName: "Default", connected: false },
        { id: "offsite", displayName: "Offsite", connected: true },
      ],
    });
    renderPage();
    await typePath();

    expect(axios.post).toHaveBeenCalledWith(
      "/api/v1/repos/offsite/paths/resolve",
      expect.objectContaining({ path: "/Users/me" }),
    );
    expect(axios.post).not.toHaveBeenCalledWith("/api/v1/paths/resolve", expect.anything());
  });
});
