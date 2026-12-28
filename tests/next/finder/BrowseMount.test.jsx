import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { Snapshots } from "../../../src/next/pages/Snapshots";

vi.mock("axios");

const REPOS = [
  { id: "r1", displayName: "NAS", connected: true },
  { id: "r2", displayName: "S3", connected: true },
];
const src = (path) => ({
  source: "me@box:" + path,
  path,
  first: "2026-10-01T00:00:00Z",
  last: "2026-12-26T00:00:00Z",
  count: 3,
});
// /a is on both targets, /b only on the NAS
const RANGES = { r1: { sources: [src("/a"), src("/b")] }, r2: { sources: [src("/a")] } };
const snap = (id, root, startTime) => ({
  id,
  rootID: root,
  startTime,
  endTime: startTime,
  summary: { size: 2048, files: 7 },
});
const HISTORY = {
  "r1|/a": [snap("s1", "k1", "2026-12-20T10:00:00Z"), snap("s2", "k2", "2026-12-26T10:00:00Z")],
  "r1|/b": [snap("s3", "k3", "2026-12-25T10:00:00Z")],
  "r2|/a": [snap("s4", "k4", "2026-12-24T10:00:00Z")],
};
let mounts;

function serve() {
  mounts = { r1: [], r2: [] };
  axios.get.mockReset().mockImplementation((url) => {
    if (url === "/api/v1/repos") {
      return Promise.resolve({ data: { repos: REPOS } });
    }
    let m = url.match(/^\/api\/v1\/repos\/(r\d)\/search-range$/);
    if (m) {
      return Promise.resolve({ data: RANGES[m[1]] });
    }
    m = url.match(/^\/api\/v1\/repos\/(r\d)\/snapshots\?(.*)$/);
    if (m) {
      const path = decodeURIComponent(new URLSearchParams(m[2]).get("path"));
      return Promise.resolve({ data: { snapshots: HISTORY[m[1] + "|" + path] } });
    }
    m = url.match(/^\/api\/v1\/repos\/(r\d)\/mounts$/);
    if (m) {
      return Promise.resolve({ data: { items: mounts[m[1]] } });
    }
    return Promise.reject(Object.assign(new Error("unknown " + url), { response: { status: 404 } }));
  });
  axios.post.mockReset().mockImplementation((url, body) => {
    if (/\/open$/.test(url)) {
      return Promise.resolve({ data: {} });
    }
    const m = url.match(/^\/api\/v1\/repos\/(r\d)\/mounts$/);
    if (m) {
      mounts[m[1]].push({ root: body.root, path: "/Volumes/kopia/" + body.root });
      return Promise.resolve({ data: { path: "/Volumes/kopia/" + body.root } });
    }
    return Promise.reject(new Error("unknown " + url));
  });
  axios.delete.mockReset().mockImplementation((url) => {
    const m = url.match(/^\/api\/v1\/repos\/(r\d)\/mounts\/(.+)$/);
    mounts[m[1]] = mounts[m[1]].filter((x) => x.root !== m[2]);
    return Promise.resolve({ data: {} });
  });
}

const renderAt = (view) => {
  const router = createMemoryRouter([{ path: "*", element: <Snapshots /> }], {
    initialEntries: ["/snapshots?view=" + view],
  });
  return render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

describe("Snapshots page: Browse and Mount", () => {
  beforeEach(() => {
    sessionStorage.clear();
    serve();
  });

  it("opens on Search and switches between the three tabs", async () => {
    renderAt("search");
    await waitFor(() => expect(screen.getByTestId("search-form")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("tab-browse"));
    await waitFor(() => expect(screen.getByLabelText("Source")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("tab-mount"));
    await waitFor(() => expect(screen.getByTestId("mount-snapshot")).toBeInTheDocument());
  });

  it("lists the snapshots of the chosen source on the chosen target, each with Browse and Restore", async () => {
    renderAt("browse");
    const table = await screen.findByRole("table", { name: "snapshots" });
    await waitFor(() => expect(within(table).getAllByText("Browse")).toHaveLength(2));
    const browse = within(table).getAllByText("Browse")[0].closest("a");
    // newest first: /a on the NAS, snapshot s2 with root k2
    expect(browse).toHaveAttribute("href", "/snapshots/dir/k2?repo=r1");
    expect(within(table).getAllByText("Restore")[0].closest("a")).toHaveAttribute(
      "href",
      "/snapshots/dir/k2/restore?repo=r1",
    );

    // another target of the same source
    fireEvent.change(screen.getByLabelText("Target"), { target: { value: "r2" } });
    await waitFor(() =>
      expect(within(screen.getByRole("table", { name: "snapshots" })).getAllByText("Browse")).toHaveLength(1),
    );

    // a source only the NAS has leaves just the NAS to pick
    fireEvent.change(screen.getByLabelText("Source"), { target: { value: "me@box:/b" } });
    await waitFor(() => expect(screen.getByLabelText("Target")).toHaveValue("r1"));
    expect(within(screen.getByLabelText("Target")).queryByText("S3")).not.toBeInTheDocument();
  });

  it("mounts the newest snapshot by default, lists it as mounted, and unmounts it", async () => {
    renderAt("mount");
    await waitFor(() => expect(screen.getByLabelText("Snapshot")).toBeInTheDocument());
    await waitFor(() => expect(screen.getByLabelText("Snapshot")).toHaveValue("s2"));
    expect(screen.getByText("Nothing is mounted.")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("mount-snapshot"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r1/mounts", { root: "k2" }));

    const table = await screen.findByRole("table", { name: "mounted snapshots" });
    await waitFor(() => expect(within(table).getByText("View snapshot")).toBeInTheDocument());
    expect(within(table).queryByText("/Volumes/kopia/k2")).not.toBeInTheDocument();
    // the row says which source and target it is
    expect(within(table).getByText("NAS")).toBeInTheDocument();

    // View snapshot opens it in the file manager, through the server
    fireEvent.click(within(table).getByText("View snapshot"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r1/mounts/k2/open", {}));

    fireEvent.click(within(table).getByText("Unmount"));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/repos/r1/mounts/k2"));
    await waitFor(() => expect(screen.getByText("Nothing is mounted.")).toBeInTheDocument());
  });

  it("mounts an older snapshot when it is picked", async () => {
    renderAt("mount");
    await waitFor(() => expect(screen.getByLabelText("Snapshot")).toHaveValue("s2"));
    fireEvent.change(screen.getByLabelText("Snapshot"), { target: { value: "s1" } });
    fireEvent.click(screen.getByTestId("mount-snapshot"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r1/mounts", { root: "k1" }));
  });
});
