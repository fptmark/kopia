import React from "react";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter, useLocation } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { trailStore } from "../../../src/next/trail";
import { SnapshotDirectory } from "../../../src/next/pages/SnapshotDirectory";
import { SnapshotRestore } from "../../../src/next/pages/SnapshotRestore";
import { entryLink, entrySize, joinPath, restoreRequest, RESTORE_DEFAULTS } from "../../../src/next/browse";

vi.mock("axios");

const entries = [
  { name: "b.txt", type: "f", obj: "o1", mtime: "2026-10-20T10:00:00Z", size: 2048 },
  { name: "Docs", type: "d", obj: "kdocs", mtime: "2026-10-21T10:00:00Z", summ: { size: 5e6, files: 12, dirs: 2 } },
  {
    name: "Bad",
    type: "d",
    obj: "kbad",
    mtime: "2026-10-21T10:00:00Z",
    summ: { size: 100, files: 1, dirs: 0, numFailed: 2, errors: [{ path: "x", error: "denied" }] },
  },
];

function Where() {
  const l = useLocation();
  return <div data-testid="where">{l.pathname}</div>;
}

const renderBrowse = (state, search = "?repo=r1") => {
  const router = createMemoryRouter(
    [
      { path: "/snapshots/dir/:oid", element: <SnapshotDirectory /> },
      { path: "*", element: <Where /> },
    ],
    { initialEntries: [{ pathname: "/snapshots/dir/kroot", search, state }] },
  );
  return render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

describe("SnapshotDirectory", () => {
  beforeEach(() => {
    axios.get.mockReset().mockImplementation(() => Promise.resolve({ data: { entries } }));
    axios.post.mockReset().mockResolvedValue({ data: {} });
    axios.delete.mockReset();
  });

  it("says which snapshot is open and what changed since the one before it", async () => {
    axios.get.mockImplementation((url) =>
      url.startsWith("/api/v1/repos/r1/snapshots/diff")
        ? Promise.resolve({ data: { added: 3, modified: 12, removed: 1 } })
        : Promise.resolve({ data: { entries } }),
    );
    renderBrowse({
      snapshot: {
        id: "s2",
        previousId: "s1",
        source: { path: "/Users/me" },
        startTime: "2026-10-26T14:00:00Z",
        summary: { size: 2048 },
      },
    });
    await waitFor(() => expect(screen.getByTestId("snapshot-facts")).toHaveTextContent("Files Added: 3"));
    const facts = screen.getByTestId("snapshot-facts");
    expect(facts).not.toHaveTextContent("Source:");
    expect(facts).toHaveTextContent(/Date: \w+day, October 26, 2026 at/);
    expect(facts).toHaveTextContent("Modified: 12");
    expect(facts).toHaveTextContent("Deleted: 1");
    expect(axios.get).toHaveBeenCalledWith("/api/v1/repos/r1/snapshots/diff", { params: { from: "s1", to: "s2" } });
  });

  it("links to the task that made the snapshot, when there is one", async () => {
    axios.get.mockImplementation((url) =>
      url === "/api/v1/repos/r1/snapshots/task"
        ? Promise.resolve({ data: { taskId: "42" } })
        : Promise.resolve({ data: { entries } }),
    );
    renderBrowse({ snapshot: { id: "s2", source: { path: "/Users/me" }, startTime: "2026-10-26T14:00:00Z" } });
    await waitFor(() => expect(screen.getByTestId("snapshot-details")).toHaveAttribute("href", "/tasks/42"));
  });

  it("keeps its breadcrumbs for the task page it opens from Details", async () => {
    axios.get.mockImplementation((url) =>
      url === "/api/v1/repos/r1/snapshots/task"
        ? Promise.resolve({ data: { taskId: "42" } })
        : Promise.resolve({ data: { entries } }),
    );
    renderBrowse({
      label: "Oct 26, 2026, 2:00 PM",
      snapshot: { id: "s2", source: { path: "/Users/me" }, startTime: "2026-10-26T14:00:00Z" },
    });
    fireEvent.click(await screen.findByTestId("snapshot-details"));
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/tasks/42"));
    expect(trailStore.get().map((c) => c.label)).toEqual(["Sources", "/Users/me", "Oct 26, 2026, 2:00 PM"]);
  });

  it("has no Details button for a snapshot with no task on record", async () => {
    axios.get.mockImplementation((url) =>
      url === "/api/v1/repos/r1/snapshots/task"
        ? Promise.resolve({ data: { taskId: "" } })
        : Promise.resolve({ data: { entries } }),
    );
    renderBrowse({ snapshot: { id: "s2", source: { path: "/Users/me" }, startTime: "2026-10-26T14:00:00Z" } });
    await waitFor(() => expect(screen.getByText("Docs/")).toBeInTheDocument());
    expect(screen.queryByTestId("snapshot-details")).not.toBeInTheDocument();
  });

  it("asks for the folder with its source, so ignored failures are not counted", async () => {
    renderBrowse({ snapshot: { id: "s2", source: { path: "/Users/me" }, startTime: "2026-10-26T14:00:00Z" } });
    await waitFor(() => expect(screen.getByText("Docs/")).toBeInTheDocument());
    expect(axios.get).toHaveBeenCalledWith("/api/v1/repos/r1/objects/kroot", { params: { source: "/Users/me" } });
  });

  it("lists folders first and links folders to the browser; a file is not a link", async () => {
    renderBrowse();
    await waitFor(() => expect(screen.getByText("Docs/")).toBeInTheDocument());

    const rows = screen.getAllByRole("row").slice(1);
    expect(rows[0]).toHaveTextContent("Bad/");
    expect(rows[1]).toHaveTextContent("Docs/");
    expect(rows[2]).toHaveTextContent("b.txt");
    expect(screen.getByText("Docs/").closest("a")).toHaveAttribute("href", "/snapshots/dir/kdocs?repo=r1");
    expect(screen.getByText("b.txt").closest("a")).toBeNull();
    expect(screen.getByText("5 MB")).toBeInTheDocument();
    expect(screen.getByText("2 KB")).toBeInTheDocument();
  });

  it("works on the target in the address: its folder, links and file actions all go to that target", async () => {
    renderBrowse(undefined, "?repo=r2");
    await waitFor(() => expect(screen.getByText("Docs/")).toBeInTheDocument());

    expect(axios.get).toHaveBeenCalledWith("/api/v1/repos/r2/objects/kroot", undefined);
    expect(screen.getByText("Docs/").closest("a")).toHaveAttribute("href", "/snapshots/dir/kdocs?repo=r2");
    expect(screen.getByTestId("restore")).toHaveAttribute("href", "/snapshots/dir/kroot/restore?repo=r2");

    fireEvent.click(screen.getByTestId("open-file"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r2/objects/o1/open", { name: "b.txt", reveal: false }),
    );
  });

  it("shows the failed files of a folder", async () => {
    renderBrowse();
    await waitFor(() => expect(screen.getByTestId("show-snapshot-errors")).toHaveTextContent("2 failed"));
  });

  it("shows the trail that led here, each step a link back", async () => {
    renderBrowse({
      label: "Docs",
      oid: "kroot",
      snapshot: {
        id: "s2",
        source: { host: "mac", userName: "me", path: "/Users/me" },
        startTime: "2026-10-26T14:00:00Z",
      },
      prevState: {
        label: "/Users/me",
        snapshot: { id: "s2", rootID: "kbase", source: { host: "mac", userName: "me", path: "/Users/me" } },
      },
    });
    await waitFor(() => expect(screen.getAllByRole("link", { name: "/Users/me" })).toHaveLength(2));
    expect(screen.getByRole("link", { name: "Sources" })).toHaveAttribute("href", "/sources");
    expect(screen.getAllByRole("link", { name: "/Users/me" })[0].getAttribute("href")).toMatch(
      /^\/snapshots\/single-source\?/,
    );
    expect(screen.queryByRole("link", { name: "History" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "/Users/me" })[1]).toHaveAttribute(
      "href",
      "/snapshots/dir/kbase?repo=r1",
    );
    expect(screen.getByText("Docs")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Docs" })).not.toBeInTheDocument();
  });

  it("restores everything listed, or only the ticked entries", async () => {
    renderBrowse();
    await waitFor(() => expect(screen.getByText("Docs/")).toBeInTheDocument());
    expect(screen.getByTestId("restore")).toHaveTextContent("Restore this folder");
    expect(screen.getByTestId("restore")).toHaveAttribute("href", "/snapshots/dir/kroot/restore?repo=r1");

    fireEvent.click(screen.getAllByRole("checkbox")[2]);
    expect(screen.getByTestId("restore")).toHaveTextContent("Restore 1 selected");
  });

  it("says when a folder is empty", async () => {
    axios.get.mockImplementation(() => Promise.resolve({ data: {} }));
    renderBrowse();
    await waitFor(() => expect(screen.getByText("This folder is empty.")).toBeInTheDocument());
  });

  it("shows each entry's handling status, looked up by its path under the source", async () => {
    axios.post.mockResolvedValue({
      data: {
        statuses: [
          { path: "b.txt", excluded: false, ignored: false },
          { path: "Docs", excluded: true, excludePattern: "/Docs/", excludeExact: true },
          { path: "Bad", excluded: false, ignored: false },
        ],
      },
    });
    renderBrowse({ snapshot: { id: "s2", source: { path: "/Users/me" }, startTime: "2026-10-26T14:00:00Z" } });
    await waitFor(() => expect(screen.getByText("Docs/")).toBeInTheDocument());

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/rules/status", {
        source: "/Users/me",
        paths: [
          { path: "b.txt", isDir: false },
          { path: "Docs", isDir: true },
          { path: "Bad", isDir: true },
        ],
      }),
    );
    await waitFor(() => expect(screen.getByText("Excluded")).toBeInTheDocument());
    expect(screen.getAllByTestId("handling-badge")).toHaveLength(3); // b.txt, Docs and Bad each get one
  });
});

const renderRestore = (search = "?repo=r1") => {
  const router = createMemoryRouter(
    [
      { path: "/snapshots/dir/:oid/restore", element: <SnapshotRestore /> },
      { path: "/tasks/:id", element: <Where /> },
    ],
    { initialEntries: ["/snapshots/dir/kroot/restore" + search] },
  );
  return render(<RouterProvider router={router} />);
};

describe("SnapshotRestore", () => {
  beforeEach(() => {
    axios.post.mockReset().mockResolvedValue({ data: { id: "task9" } });
  });

  it("needs a destination", async () => {
    renderRestore();
    fireEvent.click(screen.getByTestId("submit-button"));
    expect(screen.getByRole("alert")).toHaveTextContent("Enter where to restore to.");
    expect(axios.post).not.toHaveBeenCalled();
  });

  it("restores into a folder with the chosen options and links to the task", async () => {
    renderRestore();
    fireEvent.change(screen.getByLabelText("Destination"), { target: { value: "/tmp/out" } });
    fireEvent.click(screen.getByLabelText("Overwrite files"));
    fireEvent.click(screen.getByTestId("submit-button"));

    await waitFor(() => expect(axios.post).toHaveBeenCalled());
    const [url, req] = axios.post.mock.calls[0];
    expect(url).toBe("/api/v1/repos/r1/restore");
    expect(req.root).toBe("kroot");
    expect(req.fsOutput).toMatchObject({ targetPath: "/tmp/out", overwriteFiles: true, skipOwners: false });
    await waitFor(() =>
      expect(screen.getByRole("link", { name: "Open the task" })).toHaveAttribute("href", "/tasks/task9"),
    );
  });

  it("restores each ticked entry into the chosen folder", async () => {
    const items = [
      { obj: "o1", name: "b.txt" },
      { obj: "kdocs", name: "Docs" },
    ];
    const router = createMemoryRouter(
      [
        { path: "/snapshots/dir/:oid/restore", element: <SnapshotRestore /> },
        { path: "/tasks", element: <Where /> },
      ],
      { initialEntries: [{ pathname: "/snapshots/dir/kroot/restore", search: "?repo=r1", state: { items } }] },
    );
    render(<RouterProvider router={router} />);
    expect(screen.getByTestId("restore-summary")).toHaveTextContent("Restoring 2 selected items.");
    fireEvent.change(screen.getByLabelText("Destination folder"), { target: { value: "/tmp/out/" } });
    fireEvent.click(screen.getByTestId("submit-button"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledTimes(2));
    expect(axios.post.mock.calls.map(([, r]) => [r.root, r.fsOutput.targetPath])).toEqual([
      ["o1", "/tmp/out/b.txt"],
      ["kdocs", "/tmp/out/Docs"],
    ]);
    await waitFor(() => expect(screen.getByRole("link", { name: "Open Tasks" })).toHaveAttribute("href", "/tasks"));
  });

  it("puts a folder back where it was taken from, once confirmed", async () => {
    const snapshot = { id: "s2", source: { path: "/Users/me" }, startTime: "2026-10-26T14:00:00Z" };
    const router = createMemoryRouter([{ path: "/snapshots/dir/:oid/restore", element: <SnapshotRestore /> }], {
      initialEntries: [
        {
          pathname: "/snapshots/dir/kdocs/restore",
          search: "?repo=r1",
          state: {
            label: "Docs",
            oid: "kdocs",
            snapshot,
            items: [{ obj: "o1", name: "b.txt" }],
            prevState: { label: "Oct 26", snapshot },
          },
        },
      ],
    });
    render(<RouterProvider router={router} />);
    fireEvent.click(screen.getByLabelText("The original location, replacing what is there"));
    expect(screen.getByTestId("original-path")).toHaveTextContent("/Users/me/Docs");
    fireEvent.click(screen.getByTestId("submit-button"));
    fireEvent.click(await screen.findByTestId("confirm"));
    await waitFor(() => expect(axios.post).toHaveBeenCalled());
    expect(axios.post.mock.calls[0][1]).toMatchObject({
      root: "o1",
      fsOutput: { targetPath: "/Users/me/Docs/b.txt", overwriteFiles: true },
    });
  });

  it("offers no original location when the snapshot's source is not known", () => {
    renderRestore();
    expect(screen.queryByLabelText("The original location, replacing what is there")).not.toBeInTheDocument();
  });

  it("restores on the target in the address", async () => {
    renderRestore("?repo=r2");
    fireEvent.change(screen.getByLabelText("Destination"), { target: { value: "/tmp/out" } });
    fireEvent.click(screen.getByTestId("submit-button"));
    await waitFor(() => expect(axios.post).toHaveBeenCalled());
    expect(axios.post.mock.calls[0][0]).toBe("/api/v1/repos/r2/restore");
  });

  it("shows the zip option only for a zip file", async () => {
    renderRestore();
    expect(screen.queryByLabelText("Disable ZIP compression")).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Destination"), { target: { value: "/tmp/out.zip" } });
    expect(screen.getByLabelText("Disable ZIP compression")).toBeChecked();
  });

  it("reports a refused restore", async () => {
    axios.post.mockRejectedValue({ message: "x", response: { data: { message: "destination exists" } } });
    renderRestore();
    fireEvent.change(screen.getByLabelText("Destination"), { target: { value: "/tmp/out" } });
    fireEvent.click(screen.getByTestId("submit-button"));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Not started: destination exists"));
  });
});

describe("browse helpers", () => {
  it("joins a source's path and a path inside it, in the source's own style", () => {
    expect(joinPath("/Users/me", "a/b")).toBe("/Users/me/a/b");
    expect(joinPath("/Users/me/", "a")).toBe("/Users/me/a");
    expect(joinPath("/Users/me", "")).toBe("/Users/me");
    expect(joinPath("C:\\Users\\me", "a/b")).toBe("C:\\Users\\me\\a\\b");
  });

  it("picks the size of a file or a folder", () => {
    expect(entrySize({ size: 5 })).toBe(5);
    expect(entrySize({ summ: { size: 9 } })).toBe(9);
    expect(entrySize({})).toBe(0);
  });

  it("links folders to the page and files to a download", () => {
    expect(entryLink({ obj: "kabc", name: "d" }, "r1")).toEqual({ page: true, to: "/snapshots/dir/kabc?repo=r1" });
    expect(entryLink({ obj: "oabc", name: "a b" }, "r1")).toEqual({
      page: false,
      href: "/api/v1/repos/r1/objects/oabc?fname=a%20b",
    });
    expect(entryLink({ obj: "kabc", name: "d" }, "r1")).toEqual({ page: true, to: "/snapshots/dir/kabc?repo=r1" });
    expect(entryLink({ obj: "oabc", name: "a" }, "r1").href).toBe("/api/v1/repos/r1/objects/oabc?fname=a");
  });

  it("builds the restore request for a folder, a zip and a tar", () => {
    const f = { ...RESTORE_DEFAULTS, destination: "/x", overwriteFiles: true };
    expect(restoreRequest("k", f).fsOutput.targetPath).toBe("/x");
    expect(restoreRequest("k", { ...f, destination: "/x.zip" })).toMatchObject({
      zipFile: "/x.zip",
      uncompressedZip: true,
    });
    expect(restoreRequest("k", { ...f, destination: "/x.tar" }).tarFile).toBe("/x.tar");
    expect(restoreRequest("k", { ...f, destination: "/x.zip" }).fsOutput).toBeUndefined();
    expect(restoreRequest("k", { ...f, restoreDirEntryAtDepth: "3" }).options.restoreDirEntryAtDepth).toBe(3);
  });
});
