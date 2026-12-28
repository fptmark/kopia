import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter, useLocation } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { SnapshotHistory } from "../../../src/next/pages/SnapshotHistory";

vi.mock("axios");

const snap = (id, startTime, size, extra = {}) => ({
  id,
  startTime,
  rootID: "k" + id,
  summary: { size, files: 1311967, dirs: 212832 },
  retention: ["latest-1"],
  pins: [],
  ...extra,
});

const history = (snapshots, over = {}) => ({
  snapshots,
  unfilteredCount: snapshots.length,
  uniqueCount: snapshots.length,
  ...over,
});

const THREE = [
  snap("s3", "2026-10-23T17:22:07Z", 230e9),
  snap("s2", "2026-10-23T14:01:53Z", 204.8e9, { description: "before the cleanup", pins: ["keep"] }),
  snap("s1", "2026-10-22T09:00:00Z", 1.3e12),
];

function Where() {
  const l = useLocation();
  return <div data-testid="where">{l.pathname + l.search}</div>;
}

function serve({ list = history(THREE), stats = { snapshots: [] }, repos = null } = {}) {
  axios.get.mockImplementation((url) => {
    if (url.startsWith("/api/v1/repos") && !url.includes("/snapshots") && !url.includes("/policy")) {
      return Promise.resolve({ data: { repos: repos ?? [] } });
    }
    if (url.includes("/storage-stats")) {
      return stats instanceof Error ? Promise.reject(stats) : Promise.resolve({ data: stats });
    }
    return Promise.resolve({ data: list });
  });
}

const renderPage = (query = "userName=me&host=mac&path=%2FUsers%2Fme&repo=r1") => {
  const router = createMemoryRouter(
    [
      { path: "/snapshots/single-source", element: <SnapshotHistory /> },
      { path: "*", element: <Where /> },
    ],
    { initialEntries: ["/snapshots/single-source?" + query] },
  );
  return render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

const box = (id) => screen.getByLabelText("Select row " + id);

// the page asks for verification results with a POST that changes nothing
const changes = () => axios.post.mock.calls.filter((c) => c[0] !== "/api/v1/repos/r1/snapshots/verifications");

describe("SnapshotHistory", () => {
  beforeEach(() => {
    axios.get.mockReset();
    axios.post.mockReset().mockResolvedValue({ data: {} });
  });

  it("shows a section for each target the address names", async () => {
    serve({
      repos: [
        { id: "r1", displayName: "NAS" },
        { id: "r2", displayName: "S3" },
      ],
    });
    renderPage("userName=me&host=mac&path=%2FUsers%2Fme&repo=r1&repo=r2");

    await waitFor(() => expect(screen.getAllByTestId("target-history-section")).toHaveLength(2));
    await waitFor(() =>
      expect(screen.getAllByTestId("history-target").map((e) => e.textContent)).toEqual(["Target: NAS", "Target: S3"]),
    );
    const urls = axios.get.mock.calls.map((c) => c[0]);
    expect(urls.some((u) => u.startsWith("/api/v1/repos/r1/snapshots?"))).toBe(true);
    expect(urls.some((u) => u.startsWith("/api/v1/repos/r2/snapshots?"))).toBe(true);
  });

  it("shows the totals and one row per snapshot, newest first", async () => {
    serve({
      stats: {
        snapshots: [
          { id: "s1", newBytes: 150e9, newFiles: 600000, newDirs: 100 },
          { id: "s2", newBytes: 5e6, newFiles: 3, newDirs: 1 },
          { id: "s3", newBytes: 7e6, newFiles: 4, newDirs: 2 },
        ],
      },
    });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("history-summary")).toHaveTextContent("Snapshots3"));

    expect(screen.getByTestId("history-summary")).toHaveTextContent("Latest230 GB");
    await waitFor(() => expect(screen.getByTestId("history-summary")).toHaveTextContent("150 GB"));
    expect(screen.getByTitle("before the cleanup")).toBeInTheDocument(); // the note is a tooltip: one line per snapshot
    expect(screen.getAllByText("1.3M").length).toBe(3);
    expect(screen.getByText("pin: keep")).toBeInTheDocument();

    const dates = screen.getAllByRole("link").filter((a) => a.getAttribute("href")?.startsWith("/snapshots/dir/"));
    expect(dates.map((a) => a.getAttribute("href"))).toEqual([
      "/snapshots/dir/ks3?repo=r1",
      "/snapshots/dir/ks2?repo=r1",
      "/snapshots/dir/ks1?repo=r1",
    ]);
  });

  it("fills in New data after the list, with the counts on hover", async () => {
    serve({ stats: { snapshots: [{ id: "s3", newBytes: 7e6, newFiles: 4, newDirs: 2 }] } });
    renderPage();
    await waitFor(() => expect(screen.getByTitle("4 new files, 2 new folders")).toBeInTheDocument());
  });

  it("keeps the list when the storage stats cannot be loaded", async () => {
    serve({ stats: new Error("boom") });
    renderPage();
    await waitFor(() => expect(screen.getAllByText("—").length).toBeGreaterThanOrEqual(3));
    expect(screen.getByTitle("before the cleanup")).toBeInTheDocument(); // the note is a tooltip: one line per snapshot
  });

  it("marks a large change in logical size against the previous snapshot", async () => {
    serve();
    renderPage();
    // the 1.3 TB snapshot is the oldest, so the one after it is the change: 1.1 TB smaller
    await waitFor(() => expect(screen.getAllByTestId("size-jump")).toHaveLength(1));
    expect(screen.getByTestId("size-jump").textContent).toContain("-1.1 TB");
  });

  it("keeps Delete and Compare visible but muted until the selection allows them", async () => {
    serve();
    renderPage();
    await waitFor(() => expect(screen.getByText("Compare")).toBeInTheDocument());

    expect(screen.getByRole("button", { name: "Delete" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Compare" })).toBeDisabled();

    fireEvent.click(box("s3"));
    expect(screen.getByRole("button", { name: "Delete" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Compare" })).toBeDisabled();

    fireEvent.click(box("s1"));
    expect(screen.getByRole("button", { name: "Compare" })).toBeEnabled();
  });

  it("opens the compare page with the older snapshot first", async () => {
    serve();
    renderPage();
    await waitFor(() => expect(screen.getByText("Compare")).toBeInTheDocument());
    fireEvent.click(box("s3"));
    fireEvent.click(box("s2"));
    fireEvent.click(screen.getByRole("button", { name: "Compare" }));
    expect(screen.getByTestId("where")).toHaveTextContent("/snapshots/diff?from=s2&to=s3&repo=r1");
  });

  it("deletes the selected snapshots after confirming", async () => {
    serve();
    renderPage();
    await waitFor(() => expect(screen.getByText("Compare")).toBeInTheDocument());
    fireEvent.click(box("s1"));
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    expect(within(screen.getByRole("dialog")).getByText(/selected snapshot/)).toBeInTheDocument();
    expect(changes()).toHaveLength(0);

    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r1/snapshots/delete", {
        source: { host: "mac", userName: "me", path: "/Users/me" },
        snapshotManifestIds: ["s1"],
        deleteSourceAndPolicy: false,
      }),
    );
    await waitFor(() => expect(screen.getByText(/Deleted 1 snapshot/)).toBeInTheDocument());
  });

  it("offers to remove the whole folder when every snapshot is selected", async () => {
    serve();
    renderPage();
    await waitFor(() => expect(screen.getByText("Compare")).toBeInTheDocument());
    fireEvent.click(screen.getByLabelText("Select all on this page"));
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    fireEvent.click(screen.getByLabelText("Also remove this folder and its policy."));
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(changes()[0]?.[1].deleteSourceAndPolicy).toBe(true));
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/sources"));
  });

  it("edits a note and removes a pin", async () => {
    serve();
    renderPage();
    await waitFor(() => expect(screen.getByText("Compare")).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText("Note for s3"));
    fireEvent.change(screen.getByLabelText("Note"), { target: { value: "after cleanup" } });
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r1/snapshots/edit", {
        snapshots: ["s3"],
        description: "after cleanup",
      }),
    );

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    // there is no button for adding a pin, but an existing pin can be edited and removed
    expect(screen.queryByLabelText("Pin s3")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTitle("Edit pin"));
    fireEvent.click(screen.getByText("Remove this pin"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r1/snapshots/edit", {
        snapshots: ["s2"],
        removePins: ["keep"],
      }),
    );
  });

  it("lists a run that found nothing new as a checked, unchanged row against its snapshot", async () => {
    serve({
      list: history(THREE, {
        checks: [
          {
            snapshotId: "s3",
            rootId: "ks3",
            firstChecked: "2026-10-23T18:00:00Z",
            lastChecked: "2026-10-24T09:00:00Z",
            checks: 17,
          },
        ],
      }),
    });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("check-row")).toBeInTheDocument());

    const row = screen.getByTestId("check-row");
    expect(row).toHaveTextContent("checked, unchanged ×17");
    expect(screen.getByTestId("history-summary")).toHaveTextContent("Snapshots3"); // it is not a snapshot
    expect(within(row).queryByRole("checkbox")).not.toBeInTheDocument(); // nothing to compare, verify or delete
    // newest first: the check, then the snapshot it vouches for
    const rows = screen.getAllByRole("row").map((r) => r.textContent);
    expect(rows.findIndex((t) => t.includes("checked, unchanged"))).toBeLessThan(
      rows.findIndex((t) => t.includes("1.3M")),
    );
  });

  it("shows no checked row for a snapshot that was removed", async () => {
    serve({
      list: history(THREE, {
        checks: [
          { snapshotId: "gone", firstChecked: "2026-10-23T18:00:00Z", lastChecked: "2026-10-24T09:00:00Z", checks: 2 },
        ],
      }),
    });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("history-summary")).toBeInTheDocument());
    expect(screen.queryByTestId("check-row")).not.toBeInTheDocument();
  });

  it("offers duplicate snapshots when there are some", async () => {
    serve({ list: history(THREE, { unfilteredCount: 41, uniqueCount: 3 }) });
    renderPage();
    await waitFor(() => expect(screen.getByLabelText(/Show duplicate snapshots \(38\)/)).toBeEnabled());
    fireEvent.click(screen.getByLabelText(/Show duplicate snapshots/));
    await waitFor(() => expect(axios.get).toHaveBeenCalledWith(expect.stringContaining("&all=1")));
  });

  it("hides the duplicate snapshots box when there are none", async () => {
    serve({ list: history(THREE, { unfilteredCount: 3, uniqueCount: 3 }) });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("history-summary")).toBeInTheDocument());
    expect(screen.queryByLabelText(/Show duplicate snapshots/)).not.toBeInTheDocument();
  });

  it("keeps failures that an ignore rule covers visible, only quieter", async () => {
    const ignored = snap("s3", "2026-10-23T17:22:07Z", 230e9, {
      summary: {
        size: 230e9,
        numFailed: 0,
        ignored: 2,
        errors: [
          { path: "Library/Duet/a", error: "operation not permitted", ignored: true },
          { path: "Library/Duet/b", error: "operation not permitted", ignored: true },
        ],
      },
    });
    const failing = snap("s2", "2026-10-23T14:01:53Z", 204.8e9, { summary: { size: 1, numFailed: 3 } });
    serve({ list: history([ignored, failing]) });
    renderPage();
    await waitFor(() => expect(screen.getAllByTestId("show-snapshot-errors")).toHaveLength(2));
    const [quiet, loud] = screen.getAllByTestId("show-snapshot-errors");
    expect(quiet).toHaveTextContent("2 ignored");
    expect(quiet.parentElement).not.toHaveTextContent("OK");
    expect(loud).toHaveTextContent("3 failed");
    fireEvent.click(quiet);
    expect(screen.getByText("2 errors ignored")).toBeInTheDocument();
  });

  it("lets an empty folder be removed", async () => {
    serve({ list: history([]) });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("delete-source")).toBeInTheDocument());
    expect(screen.getByText("This folder has no snapshots.")).toBeInTheDocument();
  });
  describe("verification", () => {
    const answer = (data) =>
      axios.post.mockImplementation((url) =>
        Promise.resolve({
          data: url === "/api/v1/repos/r1/snapshots/verifications" ? data : { started: ["s1"], skipped: [] },
        }),
      );

    const verification = (over) => ({
      id: 7,
      snapshotId: "s3",
      source: "me@mac:/Users/me",
      mode: "full",
      percent: 100,
      finishedAt: "2026-10-24T09:00:00Z",
      ok: true,
      files: 1200,
      bytes: 1e9,
      readFiles: 1200,
      readBytes: 1e9,
      errorCount: 0,
      taskId: "cd",
      ...over,
    });

    it("shows what is known about each snapshot, and what is running", async () => {
      serve();
      answer({
        verifications: [
          verification(),
          verification({ id: 8, snapshotId: "s3", mode: "new" }),
          verification({ id: 9, snapshotId: "s2", ok: false, errorCount: 12 }),
        ],
        running: [
          { snapshotId: "s1", mode: "sample", percent: 10, state: "running", files: 4000, total: 10000, errors: 2 },
        ],
      });
      renderPage();
      await waitFor(() => expect(screen.getAllByTestId("verified-cell")).toHaveLength(3));
      const cells = screen.getAllByTestId("verified-cell");
      expect(cells[0]).toHaveTextContent("Added data ok"); // the latest of the two, not both
      const badge = within(cells[0]).getByText("Added data ok");
      fireEvent.mouseOver(badge);
      expect(screen.queryByTestId("verified-tooltip")).not.toBeInTheDocument(); // not at once
      await waitFor(() =>
        expect(screen.getByTestId("verified-tooltip")).toHaveTextContent(/Saturday, October 24, 2026 at .*Read back/),
      );
      expect(cells[0]).not.toHaveTextContent("Oct 24"); // the date is only in the tooltip
      expect(cells[0]).not.toHaveTextContent("Verified");
      expect(cells[1]).toHaveTextContent("12 failed");
      expect(cells[2]).toHaveTextContent("Verifying 10%");
      expect(cells[2]).toHaveTextContent("2 failed");
      expect(within(cells[2]).getByRole("progressbar")).toHaveAttribute("aria-valuenow", "40");
    });

    it("shows a moving bar before the total is known and plain text while queued", async () => {
      serve();
      answer({
        verifications: [],
        running: [
          { snapshotId: "s3", mode: "new", percent: 100, state: "running", files: 0, total: 0, errors: 0 },
          { snapshotId: "s2", mode: "full", percent: 100, state: "queued", files: 0, total: 0, errors: 0 },
        ],
      });
      renderPage();
      await waitFor(() => expect(screen.getAllByTestId("verify-running")).toHaveLength(2));
      const [starting, queued] = screen.getAllByTestId("verify-running");
      expect(starting).toHaveTextContent("Verifying added data");
      expect(within(starting).getByRole("progressbar")).not.toHaveAttribute("aria-valuenow", "0");
      expect(queued).toHaveTextContent("Queued (every file)");
      expect(within(queued).queryByRole("progressbar")).toBeNull();
    });

    it("stays indeterminate while listing even once the server already knows the file count", async () => {
      // the server fills in total from the snapshot's own file count before listing starts, well before it
      // knows how many of those still need reading -- a real percent (and the Tasks page's identical bar)
      // only appears once listing is done.
      serve();
      answer({
        verifications: [],
        running: [
          { snapshotId: "s1", mode: "full", percent: 100, state: "running", phase: "listing", files: 0, total: 9000 },
        ],
      });
      renderPage();
      await waitFor(() => expect(screen.getByTestId("verify-running")).toBeInTheDocument());
      const bar = screen.getByRole("progressbar");
      expect(bar).not.toHaveAttribute("aria-valuenow", "0");
      expect(bar.className).toMatch(/progress-bar-animated/);
      expect(screen.getByTestId("verify-running")).toHaveTextContent("Listing stored data");
    });

    it("lists the files that failed when the failed badge is clicked", async () => {
      serve();
      answer({ verifications: [verification({ ok: false, errorCount: 2 })], running: [] });
      axios.get.mockImplementation((url) => {
        if (url.startsWith("/api/v1/repos/r1/snapshots/verifications/7/failures")) {
          return Promise.resolve({
            data: {
              verification: {},
              failures: [
                { path: "/Users/me/a.bin", error: "invalid length 2, expected 1" },
                { path: "/Users/me/b.bin", error: "missing from storage" },
              ],
            },
          });
        }
        return Promise.resolve({
          data: url.startsWith("/api/v1/repos/r1/snapshots/storage-stats") ? { snapshots: [] } : history(THREE),
        });
      });
      renderPage();
      await waitFor(() => expect(screen.getByTestId("verify-failed")).toBeInTheDocument());
      fireEvent.click(screen.getByTestId("verify-failed"));
      await waitFor(() => expect(screen.getByTestId("verify-failures")).toHaveTextContent("/Users/me/b.bin"));
      expect(screen.getByRole("dialog")).toHaveTextContent("2 files failed to read back");
      expect(screen.getByTestId("verify-failures")).toHaveTextContent("invalid length 2, expected 1");
    });

    it("starts a verification of the selected snapshots with the chosen mode", async () => {
      serve();
      answer({ verifications: [], running: [] });
      renderPage();
      await waitFor(() => expect(screen.getByText("Compare")).toBeInTheDocument());
      expect(screen.getByRole("button", { name: "Verify" })).toBeDisabled();

      fireEvent.click(box("s3"));
      fireEvent.click(box("s2"));
      fireEvent.click(screen.getByRole("button", { name: "Verify" }));
      fireEvent.click(screen.getByLabelText("Verify files"));
      fireEvent.change(screen.getByLabelText("Percent of files"), { target: { value: "25" } });
      fireEvent.click(screen.getByTestId("confirm"));

      await waitFor(() =>
        expect(changes()).toContainEqual([
          "/api/v1/repos/r1/snapshots/verify",
          { snapshotIds: ["s3", "s2"], mode: "sample", percent: 25 },
        ]),
      );
      await waitFor(() => expect(screen.getByText(/Verifying 1 snapshot/)).toBeInTheDocument());
    });

    it("treats 100 percent as verifying every file, not an error", async () => {
      serve();
      answer({ verifications: [], running: [] });
      renderPage();
      await waitFor(() => expect(screen.getByText("Compare")).toBeInTheDocument());
      fireEvent.click(box("s3"));
      fireEvent.click(screen.getByRole("button", { name: "Verify" }));
      fireEvent.click(screen.getByLabelText("Verify files"));
      fireEvent.change(screen.getByLabelText("Percent of files"), { target: { value: "100" } });
      fireEvent.click(screen.getByTestId("confirm"));

      await waitFor(() =>
        expect(changes()).toContainEqual([
          "/api/v1/repos/r1/snapshots/verify",
          { snapshotIds: ["s3"], mode: "full", percent: 100 },
        ]),
      );
    });

    it("does not start a sample of 0 percent", async () => {
      serve();
      answer({ verifications: [], running: [] });
      renderPage();
      await waitFor(() => expect(screen.getByText("Compare")).toBeInTheDocument());
      fireEvent.click(box("s3"));
      fireEvent.click(screen.getByRole("button", { name: "Verify" }));
      fireEvent.click(screen.getByLabelText("Verify files"));
      fireEvent.change(screen.getByLabelText("Percent of files"), { target: { value: "0" } });
      expect(screen.getByTestId("confirm")).toBeDisabled();
    });
  });

  describe("repo scoping", () => {
    it("scopes every call to the target named in ?repo=, and names it on the page", async () => {
      serve({ repos: [{ id: "offsite", displayName: "Offsite S3" }] });
      renderPage("userName=me&host=mac&path=%2FUsers%2Fme&repo=offsite");

      await waitFor(() => expect(screen.getByTestId("history-target")).toHaveTextContent("Offsite S3"));
      expect(axios.get).toHaveBeenCalledWith(expect.stringContaining("/api/v1/repos/offsite/snapshots?"));
      await waitFor(() =>
        expect(axios.get).toHaveBeenCalledWith(
          expect.stringContaining("/api/v1/repos/offsite/snapshots/storage-stats?"),
        ),
      );
    });

    it("refuses to guess a target when ?repo= is absent: nothing is loaded", async () => {
      serve();
      renderPage("userName=me&host=mac&path=%2FUsers%2Fme");
      expect(await screen.findByText(/doesn't say which target/)).toBeInTheDocument();
      expect(screen.queryByTestId("history-summary")).not.toBeInTheDocument();
      expect(axios.get).not.toHaveBeenCalledWith(expect.stringContaining("/snapshots"));
    });
  });
});
