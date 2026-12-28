import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { SnapshotRestore } from "../../../src/next/pages/SnapshotRestore";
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
const TOP_FOLDER = {
  name: "Docs",
  type: "d",
  obj: "kdocs",
  mtime: "2026-10-21T10:00:00Z",
  summ: { size: 5e6, files: 12, dirs: 2 },
};
const TOP_FILE = { name: "b.txt", type: "f", obj: "o1", mtime: "2026-10-20T10:00:00Z", size: 2048 };

function serve() {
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
    m = url.match(/^\/api\/v1\/repos\/(r\d)\/objects\/(k\w+)$/);
    if (m) {
      return Promise.resolve({ data: { entries: [TOP_FOLDER, TOP_FILE] } });
    }
    m = url.match(/^\/api\/v1\/repos\/(r\d)\/snapshots\/task/);
    if (m) {
      return Promise.resolve({ data: { taskId: "" } });
    }
    return Promise.reject(Object.assign(new Error("unknown " + url), { response: { status: 404 } }));
  });
  axios.post.mockReset().mockImplementation((url) => {
    if (url.endsWith("/restore")) {
      return Promise.resolve({ data: { id: "task1" } });
    }
    return Promise.resolve({ data: {} });
  });
}

const renderAt = (view, query = "") => {
  const router = createMemoryRouter(
    [
      { path: "/snapshots/dir/:oid/restore", element: <SnapshotRestore /> },
      { path: "*", element: <Snapshots /> },
    ],
    { initialEntries: ["/snapshots?view=" + view + query] },
  );
  return render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

// the restores that were started (Browse also posts rule lookups)
const restores = () => axios.post.mock.calls.filter(([url]) => url.endsWith("/restore"));

// Browse's Restore button, which leads to the one restore form
const openRestore = async () => {
  renderAt("browse");
  await screen.findByText("Docs/");
  fireEvent.click(screen.getByTestId("restore"));
  await screen.findByTestId("submit-button");
};

describe("Snapshots page: Browse and Restore", () => {
  beforeEach(() => {
    sessionStorage.clear();
    serve();
  });

  it("opens on Search and switches to Browse; there is no Restore or Mount tab", async () => {
    renderAt("search");
    await waitFor(() => expect(screen.getByTestId("search-form")).toBeInTheDocument());
    expect(screen.queryByTestId("tab-mount")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("tab-browse"));
    await waitFor(() => expect(screen.getByLabelText("Source")).toBeInTheDocument());
    expect(screen.queryByTestId("tab-restore")).not.toBeInTheDocument();
  });

  it("opens Browse on the snapshot a link names, on its source and target", async () => {
    renderAt("browse", "&source=" + encodeURIComponent("me@box:/a") + "&repo=r2&snapshot=s4");
    await waitFor(() => expect(screen.getByLabelText("Snapshot")).toHaveValue("s4"));
    expect(screen.getByLabelText("Source")).toHaveValue("me@box:/a");
    expect(screen.getByLabelText("Target")).toHaveValue("r2");
    await waitFor(() =>
      expect(axios.get).toHaveBeenCalledWith("/api/v1/repos/r2/objects/k4", { params: { source: "/a" } }),
    );
  });

  it("says so, and shows the newest, when the snapshot a link names is gone", async () => {
    renderAt("browse", "&source=" + encodeURIComponent("me@box:/a") + "&repo=r1&snapshot=gone");
    await waitFor(() => expect(screen.getByLabelText("Snapshot")).toHaveValue("s2"));
    expect(screen.getByText(/no longer there/)).toBeInTheDocument();
  });

  it("browse lists the newest snapshot's top-level folders, and another when it is picked", async () => {
    renderAt("browse");
    await waitFor(() => expect(screen.getByLabelText("Snapshot")).toHaveValue("s2"));
    // newest first: /a on the NAS, snapshot s2 with root k2
    await waitFor(() =>
      expect(axios.get).toHaveBeenCalledWith("/api/v1/repos/r1/objects/k2", { params: { source: "/a" } }),
    );
    const folder = await screen.findByText("Docs/");
    expect(folder.closest("a")).toHaveAttribute("href", "/snapshots/dir/kdocs?repo=r1");
    expect(screen.getByTestId("restore")).toHaveAttribute("href", "/snapshots/dir/k2/restore?repo=r1");
    expect(screen.getByTestId("restore")).toHaveTextContent("Restore this snapshot");

    fireEvent.change(screen.getByLabelText("Snapshot"), { target: { value: "s1" } });
    await waitFor(() =>
      expect(axios.get).toHaveBeenCalledWith("/api/v1/repos/r1/objects/k1", { params: { source: "/a" } }),
    );

    // another target of the same source
    fireEvent.change(screen.getByLabelText("Target"), { target: { value: "r2" } });
    await waitFor(() =>
      expect(axios.get).toHaveBeenCalledWith("/api/v1/repos/r2/objects/k4", { params: { source: "/a" } }),
    );

    // a source only the NAS has leaves just the NAS to pick
    fireEvent.change(screen.getByLabelText("Source"), { target: { value: "me@box:/b" } });
    await waitFor(() => expect(screen.getByLabelText("Target")).toHaveValue("r1"));
    expect(within(screen.getByLabelText("Target")).queryByText("S3")).not.toBeInTheDocument();
  });

  it("a file can be opened, shown in its folder or have its path copied, without a mount", async () => {
    const writeText = vi.fn().mockResolvedValue();
    Object.assign(navigator, { clipboard: { writeText } });
    renderAt("browse");
    await screen.findByText("b.txt");

    fireEvent.click(screen.getByTestId("open-file"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r1/objects/o1/open", { name: "b.txt", reveal: false }),
    );
    fireEvent.click(screen.getByTestId("show-file"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r1/objects/o1/open", { name: "b.txt", reveal: true }),
    );
    // the path it has on the source, not a path inside the snapshot
    fireEvent.click(screen.getByTestId("copy-path"));
    expect(writeText).toHaveBeenCalledWith("/a/b.txt");
    // only files get these; a folder just opens
    expect(screen.getAllByTestId("open-file")).toHaveLength(1);
  });

  it("the restore form says what is restored, and keeps the switches folded away until asked for", async () => {
    await openRestore();
    expect(screen.getByTestId("restore-summary")).toHaveTextContent(/^Restoring \/a from the snapshot of .* on NAS\.$/);
    const options = screen.getByTestId("restore-options");
    expect(options).toHaveTextContent("Show options");
    expect(options).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(options);
    expect(options).toHaveTextContent("Hide options");
    expect(options).toHaveAttribute("aria-expanded", "true");
  });

  it("restores the newest snapshot to another folder by default", async () => {
    await openRestore();
    expect(screen.getByLabelText("Destination")).toBeInTheDocument();
    expect(screen.getByLabelText("Another folder, or a .zip or .tar file")).toBeChecked();

    fireEvent.change(screen.getByLabelText("Destination"), { target: { value: "/tmp/out" } });
    fireEvent.click(screen.getByTestId("submit-button"));
    await waitFor(() => expect(restores()).toHaveLength(1));
    const [url, req] = restores()[0];
    expect(url).toBe("/api/v1/repos/r1/restore");
    expect(req.root).toBe("k2");
    expect(req.fsOutput).toMatchObject({ targetPath: "/tmp/out", overwriteFiles: false });
    await waitFor(() => expect(screen.getByRole("link", { name: "Open the task" })).toBeInTheDocument());
  });

  it("restores an older snapshot when it is picked in Browse", async () => {
    renderAt("browse");
    await waitFor(() => expect(screen.getByLabelText("Snapshot")).toHaveValue("s2"));
    fireEvent.change(screen.getByLabelText("Snapshot"), { target: { value: "s1" } });
    await waitFor(() =>
      expect(screen.getByTestId("restore")).toHaveAttribute("href", "/snapshots/dir/k1/restore?repo=r1"),
    );
    fireEvent.click(screen.getByTestId("restore"));
    await screen.findByTestId("submit-button");
    fireEvent.change(screen.getByLabelText("Destination"), { target: { value: "/tmp/out" } });
    fireEvent.click(screen.getByTestId("submit-button"));
    await waitFor(() => expect(restores()[0]?.[1].root).toBe("k1"));
  });

  it("putting it back at the original location overwrites, but only after it is confirmed", async () => {
    await openRestore();
    fireEvent.click(screen.getByLabelText("The original location, replacing what is there"));
    expect(screen.getByTestId("original-path")).toHaveTextContent("/a");
    expect(screen.queryByLabelText("Destination")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Overwrite files")).toBeChecked();

    fireEvent.click(screen.getByTestId("submit-button"));
    expect(await screen.findByText("Restore over the original?")).toBeInTheDocument();
    expect(restores()).toHaveLength(0);

    // cancelling starts nothing
    fireEvent.click(screen.getByText("Cancel"));
    expect(restores()).toHaveLength(0);

    fireEvent.click(screen.getByTestId("submit-button"));
    fireEvent.click(await screen.findByTestId("confirm"));
    await waitFor(() => expect(restores()).toHaveLength(1));
    const [url, req] = restores()[0];
    expect(url).toBe("/api/v1/repos/r1/restore");
    expect(req.root).toBe("k2");
    expect(req.fsOutput).toMatchObject({
      targetPath: "/a",
      overwriteFiles: true,
      overwriteDirectories: true,
      overwriteSymlinks: true,
    });
  });

  it("going back to another folder turns the overwriting off again", async () => {
    await openRestore();
    fireEvent.click(screen.getByLabelText("The original location, replacing what is there"));
    fireEvent.click(screen.getByLabelText("Another folder, or a .zip or .tar file"));
    expect(screen.getByLabelText("Overwrite files")).not.toBeChecked();
  });
});
