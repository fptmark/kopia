import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { Snapshots } from "../../../src/next/pages/Snapshots";
import {
  allScopeKeys,
  availableRanges,
  hitLinks,
  resultRows,
  scopeKey,
  searchPlan,
  searchRange,
  searchScopes,
} from "../../../src/next/search";

vi.mock("axios");

const range = (sources) => ({ count: 40, first: "2026-10-01T00:00:00Z", last: new Date().toISOString(), sources });
const src = (path, first, count = 10) => ({
  source: "u@h:" + path,
  path,
  first,
  last: new Date().toISOString(),
  count,
});

const REPOS = [
  { id: "r1", displayName: "NAS", connected: true },
  { id: "r2", displayName: "S3", connected: true },
];
// /a is on both targets, /b only on the NAS
const RANGES = {
  r1: range([src("/a", "2026-10-01T00:00:00Z", 30), src("/b", "2026-10-05T00:00:00Z")]),
  r2: range([src("/a", "2026-10-08T00:00:00Z", 8)]),
};

const snap = (id, day) => ({ id, startTime: `2026-10-${String(day).padStart(2, "0")}T10:00:00Z` });
const result = (over = {}) => ({
  source: "u@h:/a",
  path: "Documents/report.xls",
  name: "report.xls",
  objectId: "obj1",
  isDir: false,
  size: 5000,
  modTime: "2026-10-20T10:00:00Z",
  firstSeen: "2026-10-01T10:00:00Z",
  lastSeen: "2026-10-23T10:00:00Z",
  snapshotCount: 1,
  snapshots: [snap("snap1", 23)],
  ...over,
});

const progress = { snapshotsDone: 5, snapshotsTotal: 5, directories: 1200 };

/** the server: ranges per target, and the status of each running search by id */
function serve(statuses = {}) {
  axios.get.mockReset().mockImplementation((url) => {
    if (url === "/api/v1/repos") {
      return Promise.resolve({ data: { repos: REPOS } });
    }
    const m = url.match(/^\/api\/v1\/repos\/(r\d)\/search-range$/);
    if (m) {
      return Promise.resolve({ data: RANGES[m[1]] });
    }
    const s = url.match(/^\/api\/v1\/search\/(.+)$/);
    if (s && statuses[s[1]]) {
      const st = statuses[s[1]];
      return st instanceof Error ? Promise.reject(st) : Promise.resolve({ data: st });
    }
    return Promise.reject(Object.assign(new Error("unknown " + url), { response: { status: 404 } }));
  });
}

const finished = (results, over = {}) => ({ running: false, progress, results, ...over });

/** a search already started on these targets when the page opens */
const searching = (...repoIds) =>
  sessionStorage.setItem("nextSearches", JSON.stringify(repoIds.map((repoId) => ({ repoId, id: "s-" + repoId }))));

const renderPage = () => {
  const router = createMemoryRouter([{ path: "*", element: <Snapshots /> }]);
  return render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

const chips = () => screen.getAllByTestId("scope-chip");

describe("Snapshots page: Search", () => {
  beforeEach(() => {
    sessionStorage.clear();
    serve();
    axios.post
      .mockReset()
      .mockImplementation((url) =>
        Promise.resolve({ data: url.endsWith("/search") ? { id: "s-" + url.split("/")[4] } : {} }),
      );
    axios.delete.mockReset().mockResolvedValue({ data: {} });
  });

  describe("where to search", () => {
    it("lists a line per source with a chip for each target that holds it, even when there is only one", async () => {
      renderPage();
      await waitFor(() => expect(screen.getAllByTestId("scope-row")).toHaveLength(2));

      const [a, b] = screen.getAllByTestId("scope-row");
      expect(within(a).getByText("/a")).toBeInTheDocument();
      expect(
        within(a)
          .getAllByTestId("scope-chip")
          .map((c) => c.textContent),
      ).toEqual([expect.stringContaining("NAS"), expect.stringContaining("S3")]);
      expect(within(b).getAllByTestId("scope-chip")).toHaveLength(1);
      expect(within(b).getByTestId("scope-chip")).toHaveTextContent("NAS");
      expect(within(b).getByTestId("scope-chip").title).toContain("10 snapshots");
      expect(screen.getByTestId("search-scopes")).toHaveTextContent("3 of 3 selected");
      chips().forEach((c) => expect(c).toHaveAttribute("aria-pressed", "true"));
    });

    it("switches one source on one target with its chip, and all of a source with its checkbox", async () => {
      renderPage();
      await waitFor(() => expect(chips()).toHaveLength(3));

      fireEvent.click(chips()[1]); // /a on S3
      expect(chips()[1]).toHaveAttribute("aria-pressed", "false");
      expect(screen.getByTestId("search-scopes")).toHaveTextContent("2 of 3 selected");
      expect(screen.getByLabelText("Search /a")).toHaveProperty("indeterminate", true);

      fireEvent.click(screen.getByLabelText("Search /a")); // some are on: turns the rest on
      expect(chips()[1]).toHaveAttribute("aria-pressed", "true");
      fireEvent.click(screen.getByLabelText("Search /a")); // all on: turns them all off
      expect(chips()[0]).toHaveAttribute("aria-pressed", "false");
      expect(chips()[1]).toHaveAttribute("aria-pressed", "false");
      expect(chips()[2]).toHaveAttribute("aria-pressed", "true");

      fireEvent.click(screen.getByTestId("select-none"));
      expect(screen.getByTestId("search-scopes")).toHaveTextContent("0 of 3 selected");
      expect(screen.getByTestId("start-search")).toBeDisabled();
      fireEvent.click(screen.getByTestId("select-all"));
      expect(screen.getByTestId("search-scopes")).toHaveTextContent("3 of 3 selected");
    });

    it("says when there is nothing to search", async () => {
      axios.get.mockImplementation((url) =>
        Promise.resolve({ data: url === "/api/v1/repos" ? { repos: [] } : range([]) }),
      );
      renderPage();
      await waitFor(() => expect(screen.getByText("There are no snapshots to search yet.")).toBeInTheDocument());
    });
  });

  describe("starting a search", () => {
    it("needs a name, then starts one search per target on just the chosen sources", async () => {
      renderPage();
      await waitFor(() => expect(chips()).toHaveLength(3));
      expect(screen.getByTestId("start-search")).toBeDisabled();

      fireEvent.click(chips()[2]); // /b on the NAS off
      fireEvent.change(screen.getByTestId("search-pattern"), { target: { value: "report*" } });
      fireEvent.click(screen.getByLabelText("Also match folder names"));
      fireEvent.click(screen.getByTestId("start-search"));

      await waitFor(() => expect(axios.post).toHaveBeenCalledTimes(2));
      expect(axios.post).toHaveBeenCalledWith(
        "/api/v1/repos/r1/search",
        expect.objectContaining({
          pattern: "report*",
          includeDirs: true,
          from: expect.any(String),
          sourcePaths: ["/a"],
        }),
      );
      expect(axios.post).toHaveBeenCalledWith(
        "/api/v1/repos/r2/search",
        expect.objectContaining({ sourcePaths: ["/a"] }),
      );
    });

    it("leaves out a target that has none of the chosen sources", async () => {
      renderPage();
      await waitFor(() => expect(chips()).toHaveLength(3));
      fireEvent.click(chips()[1]); // /a on S3 off: S3 has nothing else
      fireEvent.change(screen.getByTestId("search-pattern"), { target: { value: "x" } });
      fireEvent.click(screen.getByTestId("start-search"));

      await waitFor(() => expect(axios.post).toHaveBeenCalledTimes(1));
      expect(axios.post).toHaveBeenCalledWith(
        "/api/v1/repos/r1/search",
        expect.objectContaining({ sourcePaths: ["/a", "/b"] }),
      );
    });

    it("explains a refused search", async () => {
      axios.post.mockRejectedValue({ message: "x", response: { data: { message: "bad pattern" } } });
      renderPage();
      await waitFor(() => expect(chips()).toHaveLength(3));
      fireEvent.change(screen.getByTestId("search-pattern"), { target: { value: "[" } });
      fireEvent.click(screen.getByTestId("start-search"));
      await waitFor(() =>
        expect(screen.getByRole("alert")).toHaveTextContent("Unable to start the search: bad pattern"),
      );
    });
  });

  describe("results", () => {
    it("shows a file found once with its snapshot, source, target and buttons right in the row", async () => {
      searching("r1");
      serve({ "s-r1": finished([result()]) });
      renderPage();
      await waitFor(() => expect(screen.getAllByTestId("result-path")).toHaveLength(1));

      expect(screen.getByTestId("search-progress")).toHaveTextContent("1 result in 5 of 5 snapshots");
      expect(screen.queryByTestId("result-group")).not.toBeInTheDocument();
      const table = screen.getByRole("table", { name: "search results" });
      expect(within(table).getByText("a")).toHaveAttribute("title", "/a"); // the source chip: its last segment
      expect(within(table).getByText("NAS")).toBeInTheDocument();
      expect(screen.getByText("5 kB".replace("k", "K"))).toBeInTheDocument();
      expect(screen.getByTestId("view-result")).toHaveTextContent("View");
      expect(screen.getByTestId("view-result")).toHaveAttribute("title", "View file");
      expect(screen.getByTestId("restore-result")).toHaveAttribute("title", "Restore file");
      expect(screen.getByTestId("view-result")).toHaveAttribute(
        "href",
        "/api/v1/repos/r1/objects/obj1?fname=report.xls",
      );
      expect(screen.getByTestId("restore-result")).toHaveAttribute("href", "/snapshots/dir/obj1/restore?repo=r1");
    });

    it("opens a found folder in the browser, and says it is a folder", async () => {
      searching("r1");
      serve({ "s-r1": finished([result({ path: "Pictures", name: "Pictures", objectId: "k9", isDir: true })]) });
      renderPage();
      await waitFor(() => expect(screen.getByTestId("view-result")).toHaveTextContent("View"));
      expect(screen.getByTestId("view-result")).toHaveAttribute("title", "View dir");
      expect(screen.getByTestId("restore-result")).toHaveAttribute("title", "Restore dir");
      expect(screen.getByTestId("view-result")).toHaveAttribute("href", "/snapshots/dir/k9?repo=r1");
    });

    it("has a Browse snap button that opens the Browse tab on the snapshot the hit was found in", async () => {
      searching("r1");
      serve({ "s-r1": finished([result()]) });
      renderPage();
      const button = await screen.findByTestId("browse-snapshot");

      expect(button).toHaveTextContent("Browse snap");
      expect(button).toHaveAttribute("href", "/snapshots?view=browse&source=u%40h%3A%2Fa&repo=r1&snapshot=snap1");
      expect(button.getAttribute("title")).toMatch(/^Browse the snapshot of .* on NAS$/);
    });

    it("shows Snapshots > Browse after Browse snap, and the first crumb goes back to Search", async () => {
      searching("r1");
      serve({ "s-r1": finished([result()]) });
      renderPage();
      fireEvent.click(await screen.findByTestId("browse-snapshot"));

      const crumbs = await screen.findByLabelText("Where you are");
      expect(
        within(crumbs)
          .getAllByRole("listitem")
          .map((li) => li.textContent),
      ).toEqual(["Snapshots", "Browse"]);
      fireEvent.click(within(crumbs).getByText("Snapshots"));
      await waitFor(() => expect(screen.getByTestId("search-form")).toBeInTheDocument());
    });

    it("has no Browse snap button for a hit that doesn't say which snapshot it is in", async () => {
      searching("r1");
      serve({ "s-r1": finished([result({ snapshots: [] })]) });
      renderPage();
      await screen.findByTestId("view-result");
      expect(screen.queryByTestId("browse-snapshot")).not.toBeInTheDocument();
    });

    it("cuts a long name in the middle, keeping its end, and the whole name on hover", async () => {
      const name = "a-very-long-name-for-the-annual-report-final.xlsx";
      searching("r1");
      serve({ "s-r1": finished([result({ name, path: "Documents/" + name })]) });
      renderPage();
      const cell = await screen.findByTestId("result-path");

      const text = within(cell).getByTitle(name);
      expect(text).toHaveTextContent(name); // still all there for copying
      expect(text.querySelector(".nx-mid-tail")).toHaveTextContent(name.slice(-12));
    });

    it("folds a file in several snapshots into one row that opens to list them", async () => {
      searching("r1");
      serve({
        "s-r1": finished([
          result({ snapshots: [snap("s3", 23), snap("s2", 15), snap("s1", 5)], snapshotCount: 3 }),
          result({ path: "other.txt", name: "other.txt", objectId: "o2" }),
        ]),
      });
      renderPage();
      const group = await screen.findByTestId("result-group");

      expect(group).toHaveTextContent("3 snapshots");
      expect(group).toHaveAttribute("aria-expanded", "false");
      expect(within(group).queryByTestId("view-result")).not.toBeInTheDocument();
      expect(screen.getAllByTestId("view-result")).toHaveLength(1); // only the single hit has buttons

      fireEvent.click(group);
      expect(group).toHaveAttribute("aria-expanded", "true");
      expect(screen.getAllByTestId("view-result")).toHaveLength(4);
      expect(screen.getAllByTestId("restore-result")[0]).toHaveAttribute("href", "/snapshots/dir/obj1/restore?repo=r1");

      fireEvent.keyDown(group, { key: "Enter" });
      expect(group).toHaveAttribute("aria-expanded", "false");
      expect(screen.getAllByTestId("view-result")).toHaveLength(1);
    });

    it("opens a lone result with several hits by itself", async () => {
      searching("r1");
      serve({ "s-r1": finished([result({ snapshots: [snap("s2", 15), snap("s1", 5)], snapshotCount: 2 })]) });
      renderPage();
      const group = await screen.findByTestId("result-group");
      expect(group).toHaveAttribute("aria-expanded", "true");
      expect(screen.getAllByTestId("view-result")).toHaveLength(2);
    });

    it("joins the same file found on two targets, and keeps a changed file apart", async () => {
      searching("r1", "r2");
      serve({
        "s-r1": finished([result(), result({ objectId: "new", size: 9, snapshots: [snap("s5", 25)] })]),
        "s-r2": finished([result({ objectId: "obj-s3" })]),
      });
      renderPage();
      await waitFor(() => expect(screen.getAllByTestId("result-path")).toHaveLength(2));

      const group = screen.getByTestId("result-group");
      expect(group).toHaveTextContent("2 snapshots");
      expect(group).toHaveTextContent("2 targets");

      fireEvent.click(group);
      const restores = screen.getAllByTestId("restore-result").map((a) => a.getAttribute("href"));
      expect(restores).toContain("/snapshots/dir/obj1/restore?repo=r1");
      expect(restores).toContain("/snapshots/dir/obj-s3/restore?repo=r2"); // each target's own object
    });

    it("drops the hits of a chip that is switched off afterwards", async () => {
      searching("r1", "r2");
      serve({ "s-r1": finished([result()]), "s-r2": finished([result({ objectId: "obj-s3" })]) });
      renderPage();
      await screen.findByTestId("result-group");

      fireEvent.click(chips()[1]); // /a on S3
      await waitFor(() => expect(screen.queryByTestId("result-group")).not.toBeInTheDocument());
      expect(screen.getByTestId("restore-result")).toHaveAttribute("href", "/snapshots/dir/obj1/restore?repo=r1");
    });

    it("looks up handling status by the bare source path, not the user@host:path string", async () => {
      searching("r1");
      serve({ "s-r1": finished([result()]) });
      axios.post.mockImplementation((url) =>
        url === "/api/v1/rules/status"
          ? Promise.resolve({ data: { statuses: [{ path: "Documents/report.xls", excluded: true }] } })
          : Promise.resolve({ data: {} }),
      );
      renderPage();
      await waitFor(() =>
        expect(axios.post).toHaveBeenCalledWith("/api/v1/rules/status", {
          source: "/a",
          paths: [{ path: "Documents/report.xls", isDir: false }],
        }),
      );
      await waitFor(() => expect(screen.getByText("Excluded")).toBeInTheDocument());
    });

    it("says when nothing matched, and clears the results on every target", async () => {
      searching("r1", "r2");
      serve({ "s-r1": finished([]), "s-r2": finished([]) });
      renderPage();
      await waitFor(() => expect(screen.getByTestId("no-results")).toBeInTheDocument());

      fireEvent.click(screen.getByTestId("clear-results"));
      await waitFor(() => expect(screen.queryByTestId("search-progress")).not.toBeInTheDocument());
      expect(axios.delete).toHaveBeenCalledWith("/api/v1/search/s-r1");
      expect(axios.delete).toHaveBeenCalledWith("/api/v1/search/s-r2");
      expect(sessionStorage.getItem("nextSearches")).toBeNull();
    });

    it("shows progress over every target while they run, with Cancel", async () => {
      searching("r1", "r2");
      const running = (done) => ({
        running: true,
        progress: { snapshotsDone: done, snapshotsTotal: 5, directories: 40 },
        results: [],
      });
      serve({ "s-r1": running(2), "s-r2": running(1) });
      renderPage();
      await waitFor(() => expect(screen.getByTestId("search-progress")).toHaveTextContent("snapshot 3 of 10"));
      fireEvent.click(screen.getByTestId("cancel-search"));
      await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/search/s-r1"));
      expect(axios.delete).toHaveBeenCalledWith("/api/v1/search/s-r2");
    });

    it("warns when there are too many matches, and shows a search error", async () => {
      searching("r1");
      serve({ "s-r1": finished([result()], { truncated: true, error: "out of memory" }) });
      renderPage();
      await waitFor(() => expect(screen.getByText(/Too many matches/)).toBeInTheDocument());
      expect(screen.getByText("out of memory")).toBeInTheDocument();
    });

    it("drops a search the server no longer knows", async () => {
      searching("r1");
      serve({ "s-r1": Object.assign(new Error("gone"), { response: { status: 404 } }) });
      renderPage();
      await waitFor(() => expect(sessionStorage.getItem("nextSearches")).toBeNull());
    });
  });
});

describe("search model", () => {
  const scopes = searchScopes([
    { repoId: "r1", name: "NAS", range: RANGES.r1 },
    { repoId: "r2", name: "S3", range: RANGES.r2 },
    { repoId: "r3", name: "down", range: null },
  ]);

  it("groups the targets of each source", () => {
    expect(scopes.map((s) => [s.path, s.targets.map((t) => t.repoId)])).toEqual([
      ["/a", ["r1", "r2"]],
      ["/b", ["r1"]],
    ]);
    expect(allScopeKeys(scopes)).toEqual(["u@h:/a|r1", "u@h:/a|r2", "u@h:/b|r1"]);
  });

  it("plans one search per target on its chosen source paths", () => {
    expect(searchPlan(scopes, new Set(allScopeKeys(scopes)))).toEqual([
      { repoId: "r1", sourcePaths: ["/a", "/b"] },
      { repoId: "r2", sourcePaths: ["/a"] },
    ]);
    expect(searchPlan(scopes, new Set([scopeKey("u@h:/a", "r2")]))).toEqual([{ repoId: "r2", sourcePaths: ["/a"] }]);
  });

  it("builds rows with a hit per snapshot, newest first, and the folder the file is in", () => {
    const [row] = resultRows([{ repoId: "r1", results: [result({ snapshots: [snap("s1", 5), snap("s2", 15)] })] }]);
    expect(row.dir).toBe("/a/Documents");
    expect(row.hits.map((h) => h.snapshotId)).toEqual(["s2", "s1"]);
  });

  it("falls back to the last snapshot when a server lists none", () => {
    const [row] = resultRows([{ repoId: "r1", results: [result({ snapshots: undefined })] }]);
    expect(row.hits).toHaveLength(1);
    expect(row.hits[0].startTime).toBe("2026-10-23T10:00:00Z");
  });

  it("writes the folder of a hit in the style of its source's own path (Windows too)", () => {
    const [unix] = resultRows([{ repoId: "r1", results: [result({ path: "Documents/report.xls" })] }]);
    expect(unix.dir).toBe("/a/Documents");
    const win = result({ source: "u@h:C:\\Users\\me", path: "Documents/report.xls" });
    const [row] = resultRows([{ repoId: "r1", results: [win] }]);
    expect(row.dir).toBe("C:\\Users\\me\\Documents");
  });

  it("links a hit to its own target", () => {
    const [row] = resultRows([{ repoId: "r2", results: [result({ name: "a b.txt" })] }]);
    expect(hitLinks(row, row.hits[0])).toEqual({
      snapshot: "/snapshots?view=browse&source=u%40h%3A%2Fa&repo=r2&snapshot=snap1",
      view: "/api/v1/repos/r2/objects/obj1?fname=a%20b.txt",
      browse: null,
      restore: "/snapshots/dir/obj1/restore?repo=r2",
    });
    const [dir] = resultRows([{ repoId: "r2", results: [result({ isDir: true, objectId: "k1" })] }]);
    expect(hitLinks(dir, dir.hits[0]).browse).toBe("/snapshots/dir/k1?repo=r2");
  });
});

describe("search helpers", () => {
  const now = new Date("2026-10-23T12:00:00");

  it("builds the time range", () => {
    expect(searchRange("all", "", "", now)).toEqual({});
    expect(new Date(searchRange("30", "", "", now).from).getTime()).toBe(now.getTime() - 30 * 86400e3);
    expect(searchRange("thisYear", "", "", now).from).toBe(new Date(2026, 0, 1).toISOString());
    expect(searchRange("lastYear", "", "", now)).toEqual({
      from: new Date(2025, 0, 1).toISOString(),
      to: new Date(2025, 11, 31, 23, 59, 59, 999).toISOString(),
    });
    expect(searchRange("custom", "2026-10-01", "", now)).toEqual({
      from: new Date("2026-10-01T00:00:00").toISOString(),
    });
  });

  it("offers only ranges that add something", () => {
    const values = (a) => availableRanges(a, now).map((r) => r.value);
    expect(values(null)).toEqual(["all", "custom"]);
    expect(values({ count: 5, first: "2026-10-20T00:00:00Z", last: "2026-10-23T00:00:00Z" })).toEqual([
      "5",
      "thisYear",
      "all",
      "custom",
    ]);
    expect(values({ count: 5, first: "2026-06-01T00:00:00Z", last: "2026-10-23T00:00:00Z" })).toEqual([
      "5",
      "30",
      "60",
      "90",
      "thisYear",
      "all",
      "custom",
    ]);
  });
});
