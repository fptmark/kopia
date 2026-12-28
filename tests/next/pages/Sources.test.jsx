import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter, useLocation } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { Sources } from "../../../src/next/pages/Sources";
import { sizeJump, uploadProgress } from "../../../src/next/snapshots";

vi.mock("axios");
vi.mock("../../../src/components/SnapshotFrequency", () => ({ SnapshotFrequency: () => <span>frequency</span> }));

const src = (path, user = "me") => ({ userName: user, host: "mac", path });

/** One source, assigned to a single repo (the common case these tests cover) -- {path, status fields...}. */
const group = (path, status = {}, { user = "me", repoId = "default", displayName = "Default" } = {}) => ({
  source: src(path, user),
  repos: [{ repoId, displayName, status: { status: "IDLE", ...status } }],
});

const sources = (over = {}) => ({
  localUsername: "me",
  localHost: "mac",
  multiUser: false,
  sources: [
    group("/Users/me", {
      lastSnapshot: {
        startTime: new Date(Date.now() - 3600e3).toISOString(),
        stats: { totalSize: 230e9 },
        rootEntry: { summ: { numFailed: 6, errors: [{ path: "a", error: "denied" }] } },
      },
      schedule: { intervalSeconds: 3600 },
    }),
    group("/Applications", {
      overdue: true,
      lastSnapshot: { startTime: new Date(Date.now() - 40 * 3600e3).toISOString(), stats: { totalSize: 47e9 } },
      schedule: { intervalSeconds: 3600 },
    }),
    group("/Other", { status: "PAUSED", schedule: {} }, { user: "you" }),
  ],
  ...over,
});

const renderPage = (prefs = {}) => {
  const router = createMemoryRouter([{ path: "*", element: <Sources /> }]);
  return render(
    <UIPreferencesContext.Provider
      value={{ pageSize: 25, bytesStringBase2: false, setDefaultSnapshotViewAll: vi.fn(), ...prefs }}
    >
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="history-page">{location.pathname + location.search}</div>;
}

/** Renders Snapshots with a real second route at the history URL, so a row-click navigation (done via
 * useNavigate, not a plain <a href>) can be observed by what actually rendered. */
const renderWithHistoryRoute = (prefs = {}) => {
  const router = createMemoryRouter(
    [
      { path: "/snapshots", element: <Sources /> },
      { path: "/snapshots/single-source", element: <LocationProbe /> },
    ],
    { initialEntries: ["/snapshots"] },
  );
  return render(
    <UIPreferencesContext.Provider
      value={{ pageSize: 25, bytesStringBase2: false, setDefaultSnapshotViewAll: vi.fn(), ...prefs }}
    >
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

/** Opens a group's expand row -- where the per-repo detail and actions (Policy/Verify/Snapshot now/Cancel,
 * deferred/unchanged badges, Last verify) live. */
const expand = async (path) => {
  await waitFor(() => expect(screen.getByText(path)).toBeInTheDocument());
  fireEvent.click(screen.getByText(path).closest("tr"));
  await waitFor(() => expect(screen.getAllByTestId("repo-status-row").length).toBeGreaterThan(0));
};

describe("Sources page", () => {
  beforeEach(() => {
    axios.get.mockReset().mockResolvedValue({ data: sources() });
    axios.post.mockReset().mockResolvedValue({ data: {} });
  });

  it("lists the folders with logical size and how long ago, as plain text (not a link)", async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText("/Users/me")).toBeInTheDocument());

    expect(screen.getByText("Logical size")).toBeInTheDocument();
    expect(screen.getByText("230 GB")).toBeInTheDocument();
    expect(screen.getByText("1 h ago")).toBeInTheDocument();
    expect(screen.getByText("/Users/me").closest("a")).toBeNull();
  });

  it("toggles the per-target detail open on row click, and closed again on a second click", async () => {
    renderPage();
    await expand("/Users/me");
    expect(screen.getAllByTestId("repo-status-row").length).toBeGreaterThan(0);

    fireEvent.click(screen.getByText("/Users/me").closest("tr"));
    await waitFor(() => expect(screen.queryAllByTestId("repo-status-row").length).toBe(0));
  });

  it("gives the source row one History button, which opens the history on every assigned target", async () => {
    axios.get.mockResolvedValue({
      data: sources({
        sources: [
          {
            source: src("/Users/me"),
            repos: [
              { repoId: "a", displayName: "A", status: { status: "IDLE" } },
              { repoId: "b", displayName: "B", status: { status: "IDLE" } },
            ],
          },
        ],
      }),
    });
    renderPage();
    await waitFor(() => expect(screen.getByText("/Users/me")).toBeInTheDocument());

    const buttons = screen.getAllByTestId("view-history");
    expect(buttons).toHaveLength(1);
    expect(buttons[0]).toHaveTextContent(/^History$/);
    expect(buttons[0].getAttribute("href")).toBe(
      "/snapshots/single-source?userName=me&host=mac&path=%2FUsers%2Fme&repo=a&repo=b",
    );
  });

  it("gives each target of an expanded source its own History button", async () => {
    renderPage();
    await expand("/Users/me");

    expect(screen.getByTestId("target-history").getAttribute("href")).toBe(
      "/snapshots/single-source?userName=me&host=mac&path=%2FUsers%2Fme&repo=default",
    );
  });

  it("navigates straight to a target's own filtered history when its row (not a button) is clicked", async () => {
    renderWithHistoryRoute();
    await expand("/Users/me");

    fireEvent.click(screen.getByTestId("repo-status-row"));
    await waitFor(() =>
      expect(screen.getByTestId("history-page")).toHaveTextContent(
        "/snapshots/single-source?userName=me&host=mac&path=%2FUsers%2Fme&repo=default",
      ),
    );
  });

  it("shows which repos a source is assigned to", async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText("/Users/me")).toBeInTheDocument());
    expect(screen.getAllByText("Default").length).toBeGreaterThan(0);
  });

  it("marks a snapshot that is overdue and shows only the local owner by default", async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText("/Applications")).toBeInTheDocument());
    const chip = screen.getByText("Default", { selector: ".nx-chip-err" });
    expect(chip).toHaveAttribute("title", expect.stringContaining("Overdue"));
    expect(screen.queryByText("/Other")).not.toBeInTheDocument();
  });

  it("marks a freshly assigned target with no snapshot yet as red, not merely informational", async () => {
    axios.get.mockResolvedValue({
      data: sources({ sources: [group("/srv/new", { schedule: { intervalSeconds: 3600 } })] }),
    });
    renderPage();
    await waitFor(() => expect(screen.getByText("/srv/new")).toBeInTheDocument());
    const chip = screen.getByText("Default", { selector: ".nx-chip-err" });
    expect(chip).toHaveAttribute("title", expect.stringContaining("No snapshot yet"));
  });

  it("shows why a due snapshot is being held back, naming the reason on hover", async () => {
    axios.get.mockResolvedValue({
      data: sources({
        sources: [
          group("/Users/me", {
            deferredReason: "Lid closed on battery -- deferred until the lid opens or it's plugged in.",
            lastSnapshot: { startTime: new Date(Date.now() - 3600e3).toISOString(), stats: { totalSize: 1e6 } },
            schedule: { intervalSeconds: 3600 },
          }),
        ],
      }),
    });
    renderPage();
    await expand("/Users/me");

    const badge = screen.getByText("deferred");
    expect(badge).toBeInTheDocument();
    expect(badge).toHaveAttribute("title", "Lid closed on battery -- deferred until the lid opens or it's plugged in.");
    expect(screen.queryByText("overdue")).not.toBeInTheDocument();
  });

  it("flags a source that was checked more recently than its last real snapshot as unchanged, not overdue", async () => {
    axios.get.mockResolvedValue({
      data: sources({
        sources: [
          group("/var/log", {
            lastSnapshot: { startTime: new Date(Date.now() - 48 * 3600e3).toISOString(), stats: { totalSize: 1e6 } },
            lastRun: new Date(Date.now() - 3600e3).toISOString(),
            lastRunUnchanged: true,
            schedule: { intervalSeconds: 3600 },
          }),
        ],
      }),
    });
    renderPage();
    await expand("/var/log");
    expect(screen.getByText("checked, unchanged")).toBeInTheDocument();
  });

  it("does not show unchanged for a source that just backed up new data, even though lastRun is later than lastSnapshot's own start time", async () => {
    axios.get.mockResolvedValue({
      data: sources({
        sources: [
          group("/Users/me", {
            lastSnapshot: { startTime: new Date(Date.now() - 60e3).toISOString(), stats: { totalSize: 128e9 } },
            lastRun: new Date(Date.now() - 59e3).toISOString(),
            lastRunUnchanged: false,
            schedule: { intervalSeconds: 3600 },
          }),
        ],
      }),
    });
    renderPage();
    await expand("/Users/me");
    expect(screen.queryByText("checked, unchanged")).not.toBeInTheDocument();
  });

  it("shows other owners when asked, and remembers the choice", async () => {
    axios.get.mockResolvedValue({ data: sources({ multiUser: true }) });
    const setAll = vi.fn();
    renderPage({ setDefaultSnapshotViewAll: setAll });
    await waitFor(() => expect(screen.getByLabelText("Owner")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Owner"), { target: { value: "all" } });
    expect(setAll).toHaveBeenCalledWith(true);
    expect(screen.getByText("/Other")).toBeInTheDocument();
    const chip = screen.getByText("Default", { selector: ".nx-chip-warn" });
    expect(chip).toHaveAttribute("title", expect.stringContaining("Paused"));
    expect(screen.getByText("you@mac")).toBeInTheDocument();
  });

  it("shows the failed files of a snapshot and opens them", async () => {
    renderPage();
    await waitFor(() => expect(screen.getByTestId("show-snapshot-errors")).toBeInTheDocument());
    expect(screen.getByTestId("show-snapshot-errors")).toHaveTextContent("6 failed");

    fireEvent.click(screen.getByTestId("show-snapshot-errors"));
    expect(screen.getByTestId("snapshot-errors")).toBeInTheDocument();
  });

  it("starts a snapshot, scoped to the repo it's assigned to", async () => {
    renderPage();
    await expand("/Users/me");
    fireEvent.click(screen.getAllByTestId("snapshot-now")[0]);
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith(expect.stringContaining("/api/v1/repos/default/sources/upload?"), {}),
    );
  });

  it("shows progress, details and Cancel for a running snapshot", async () => {
    axios.get.mockResolvedValue({
      data: sources({
        sources: [
          group("/Users/me", {
            status: "UPLOADING",
            currentTask: "t1",
            upload: { hashedBytes: 1e9, cachedBytes: 1e9, estimatedBytes: 4e9, directory: "/Users/me/x" },
          }),
        ],
      }),
    });
    renderPage();
    await expand("/Users/me");
    expect(screen.getByTestId("snapshot-uploading")).toBeInTheDocument();
    expect(screen.getByText(/2 GB \/ 4 GB 50%/)).toBeInTheDocument();
    expect(screen.getByText("Details")).toHaveAttribute("href", "/tasks/t1");

    fireEvent.click(screen.getByText("Cancel"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith(expect.stringContaining("/api/v1/repos/default/sources/cancel?"), {}),
    );
  });

  it("shows a pending snapshot", async () => {
    axios.get.mockResolvedValue({ data: sources({ sources: [group("/Users/me", { status: "PENDING" })] }) });
    renderPage();
    await expand("/Users/me");
    expect(screen.getByTestId("snapshot-pending")).toBeInTheDocument();
  });

  describe("Last verify (per target, in the expanded row)", () => {
    const withSnapshotId = (id) =>
      sources({
        sources: [
          group("/Users/me", {
            lastSnapshot: { id, startTime: new Date(Date.now() - 3600e3).toISOString(), stats: { totalSize: 1e9 } },
            schedule: { intervalSeconds: 3600 },
          }),
        ],
      });

    /** sourceVerifications: each target's latest verify of the source; current: verifies of the listed snapshots. */
    const mockVerifications = (sourceVerifications, current = [], attempts = []) =>
      axios.post.mockImplementation((url) => {
        if (url.includes("/sources/verifications")) {
          return Promise.resolve({ data: { verifications: sourceVerifications, attempts } });
        }
        return Promise.resolve({ data: url.includes("/snapshots/verifications") ? { verifications: current } : {} });
      });

    const verification = (snapshotId) => ({
      id: 1,
      source: "me@mac:/Users/me",
      repoId: "default",
      snapshotId,
      mode: "new",
      ok: true,
      finishedAt: new Date().toISOString(),
    });

    const targetRow = () => within(screen.getByTestId("repo-status-row"));

    it("says never when the source has no verification at all", async () => {
      axios.get.mockResolvedValue({ data: withSnapshotId("s1") });
      mockVerifications([]);
      renderPage();
      await expand("/Users/me");
      await waitFor(() => expect(screen.getAllByText("never").length).toBeGreaterThan(0));
    });

    it("shows the time with no warning when the latest verification matches the current snapshot", async () => {
      axios.get.mockResolvedValue({ data: withSnapshotId("s1") });
      mockVerifications([verification("s1")], [verification("s1")]);
      renderPage();
      await expand("/Users/me");
      await waitFor(() => expect(targetRow().getByText("just now")).toBeInTheDocument());
      expect(targetRow().queryByText("never")).not.toBeInTheDocument();
      expect(targetRow().queryByText("⚠")).not.toBeInTheDocument();
    });

    it("notes, with an asterisk and no link, when a newer snapshot has been taken and nothing will verify it", async () => {
      axios.get.mockResolvedValue({ data: withSnapshotId("s2") });
      mockVerifications([verification("s1")]);
      renderPage();
      await expand("/Users/me");
      const note = await waitFor(() =>
        targetRow()
          .getAllByText("*")
          .find((e) => e.title.includes("newer snapshot")),
      );
      expect(note).not.toHaveClass("text-warning");
      expect(note.closest("a")).toBeNull();
      expect(targetRow().queryByText("⚠")).not.toBeInTheDocument();
    });

    it("warns, linking to history, when the last verify found problems", async () => {
      axios.get.mockResolvedValue({ data: withSnapshotId("s1") });
      mockVerifications([{ ...verification("s1"), ok: false }], [{ ...verification("s1"), ok: false }]);
      renderPage();
      await expand("/Users/me");
      await waitFor(() => expect(targetRow().getByText("⚠")).toBeInTheDocument());
      expect(targetRow().getByText("⚠").closest("a")).toHaveAttribute(
        "href",
        expect.stringContaining("/snapshots/single-source?"),
      );
      expect(targetRow().getByText("⚠").closest("a")).toHaveAttribute(
        "title",
        expect.stringContaining("found problems"),
      );
    });

    it("warns when the last verify was canceled before it finished, which records no verification", async () => {
      axios.get.mockResolvedValue({ data: withSnapshotId("s1") });
      const canceled = {
        repoId: "default",
        source: "me@mac:/Users/me",
        taskId: "c6e",
        status: "CANCELED",
        cancelReason: "no response from storage for 2m15s",
        finishedAt: new Date(Date.now() + 60e3).toISOString(),
      };
      mockVerifications([verification("s1")], [verification("s1")], [canceled]);
      renderPage();
      await expand("/Users/me");
      await waitFor(() => expect(targetRow().getByText("⚠")).toBeInTheDocument());
      expect(targetRow().getByText("⚠").closest("a")).toHaveAttribute(
        "title",
        expect.stringMatching(/canceled before it finished.*no response from storage for 2m15s/),
      );
    });

    it("does not warn about a newer snapshot when an automatic verify will cover it", async () => {
      const data = withSnapshotId("s2");
      data.sources[0].repos[0].status.schedule.afterSnapshotVerify = "new";
      axios.get.mockResolvedValue({ data });
      mockVerifications([verification("s1")]);
      renderPage();
      await expand("/Users/me");
      await waitFor(() => expect(targetRow().getByText("just now")).toBeInTheDocument());
      expect(targetRow().queryByText("⚠")).not.toBeInTheDocument();
    });
  });

  it("shows an aggregate Last verify on the collapsed row itself", async () => {
    axios.get.mockResolvedValue({ data: sources() });
    axios.post.mockImplementation((url) =>
      Promise.resolve({
        data: url.includes("/sources/verifications")
          ? {
              verifications: [
                {
                  source: "me@mac:/Users/me",
                  snapshotId: "whatever",
                  mode: "full",
                  finishedAt: new Date().toISOString(),
                },
              ],
            }
          : {},
      }),
    );
    renderPage();
    await waitFor(() => expect(screen.getByText("/Users/me")).toBeInTheDocument());
    await waitFor(() => expect(screen.getAllByText("just now").length).toBeGreaterThan(0));
  });

  describe("Manage targets", () => {
    const TWO_REPOS = [
      { id: "default", displayName: "Default" },
      { id: "offsite", displayName: "Offsite" },
    ];
    // what the Targets dialog and the Add dialog load: the repos, the templates that exist, the pairs' templates
    const serveTargets = ({ repos = TWO_REPOS, templates = [], pairs = [] } = {}) =>
      axios.get.mockImplementation((url) =>
        Promise.resolve({
          data: url.includes("/policy-templates/list")
            ? { templates }
            : url.includes("/policy-pairs/list")
              ? { pairs }
              : url.includes("/api/v1/repos")
                ? { repos }
                : sources(),
        }),
      );
    const openTargets = async () => {
      renderPage();
      await waitFor(() => expect(screen.getByText("/Users/me")).toBeInTheDocument());
      fireEvent.click(screen.getAllByTestId("edit-assignment")[0]);
      await waitFor(() => expect(screen.getByText("Targets for /Users/me")).toBeInTheDocument());
    };

    it("lists a target in use with its templates and Remove, and one not in use with Add target", async () => {
      serveTargets({
        pairs: [{ source: "/Users/me", repoId: "default", templates: [{ level: "global", key: "" }] }],
      });
      await openTargets();

      await waitFor(() => expect(screen.getByTestId("remove-target-default")).toBeInTheDocument());
      expect(screen.getByTestId("edit-policy-default")).toBeInTheDocument();
      expect(screen.getByTestId("add-target-offsite")).toBeInTheDocument();
      expect(screen.queryByTestId("remove-target-offsite")).not.toBeInTheDocument();
      expect(screen.getByTestId("template-chip")).toHaveTextContent("Global");
    });

    it("adds a target from the templates ticked, creating a missing one blank", async () => {
      serveTargets({ templates: [{ level: "source", key: "/Users/me" }] });
      axios.put.mockReset().mockResolvedValue({ data: {} });
      await openTargets();

      fireEvent.click(await screen.findByTestId("add-target-offsite"));
      await waitFor(() => expect(screen.getByTestId("template-choices")).toBeInTheDocument());
      expect(screen.getByTestId("template-use-target:offsite")).toBeChecked();
      fireEvent.click(screen.getByTestId("add-pair"));

      await waitFor(() =>
        expect(axios.put).toHaveBeenCalledWith("/api/v1/repos/offsite/policy-pairs/templates", {
          source: "/Users/me",
          templates: [
            { level: "global", key: "" },
            { level: "source", key: "/Users/me" },
            { level: "target", key: "offsite" },
          ],
        }),
      );
      expect(axios.post).toHaveBeenCalledWith(
        expect.stringContaining("/api/v1/repos/offsite/sources"),
        expect.objectContaining({ path: "/Users/me", policy: {} }),
      );
      expect(axios.post).toHaveBeenCalledWith("/api/v1/policy-templates?level=target&key=offsite", {});
      // nothing in the new policy sets a schedule, so it says so
      await waitFor(() => expect(screen.getByTestId("set-schedule-offsite")).toBeInTheDocument());
    });

    it("leaves out a template that is unticked, but Global always applies", async () => {
      serveTargets({ templates: [{ level: "source", key: "/Users/me" }] });
      axios.put.mockReset().mockResolvedValue({ data: {} });
      await openTargets();

      fireEvent.click(await screen.findByTestId("add-target-offsite"));
      await waitFor(() => expect(screen.getByTestId("template-choices")).toBeInTheDocument());
      fireEvent.click(screen.getByTestId("template-use-target:offsite"));
      fireEvent.click(screen.getByTestId("template-use-source:/Users/me"));
      expect(screen.getByTestId("template-use-global:")).toBeChecked();
      expect(screen.getByTestId("template-use-global:")).toBeDisabled();
      fireEvent.click(screen.getByTestId("add-pair"));

      await waitFor(() =>
        expect(axios.put).toHaveBeenCalledWith("/api/v1/repos/offsite/policy-pairs/templates", {
          source: "/Users/me",
          templates: [{ level: "global", key: "" }],
        }),
      );
      expect(axios.post).not.toHaveBeenCalledWith(expect.stringContaining("/policy-templates?"), expect.anything());
    });

    it("requires typing the folder name before Keep/Delete enable when removing a target, then sends the choice", async () => {
      serveTargets({ repos: [{ id: "default", displayName: "Default" }] });
      await openTargets();

      fireEvent.click(await screen.findByTestId("remove-target-default"));
      await waitFor(() => expect(screen.getByTestId("confirm-remove-target-name")).toBeInTheDocument());
      expect(screen.getByTestId("remove-target-keep")).toBeDisabled();
      expect(screen.getByTestId("remove-target-delete")).toBeDisabled();

      fireEvent.change(screen.getByTestId("confirm-remove-target-name"), { target: { value: "me" } });
      expect(screen.getByTestId("remove-target-keep")).not.toBeDisabled();
      fireEvent.click(screen.getByTestId("remove-target-keep"));

      await waitFor(() =>
        expect(axios.post).toHaveBeenCalledWith(
          expect.stringContaining("/api/v1/repos/default/sources/unassign"),
          expect.objectContaining({ keepSnapshots: true }),
        ),
      );
    });

    describe("Delete source", () => {
      const serveSource = (path, repoIds) =>
        axios.get.mockImplementation((url) =>
          Promise.resolve({
            data: url.includes("/api/v1/repos")
              ? { repos: repoIds.map((id) => ({ id, displayName: id })) }
              : sources({
                  sources: [
                    {
                      source: src(path),
                      repos: repoIds.map((id) => ({ repoId: id, displayName: id, status: { status: "IDLE" } })),
                    },
                  ],
                }),
          }),
        );

      const openDialog = async (path) => {
        renderPage();
        await waitFor(() => expect(screen.getByText(path)).toBeInTheDocument());
        fireEvent.click(screen.getByTestId("delete-source"));
        await waitFor(() => expect(screen.getByTestId("delete-source-confirm")).toBeInTheDocument());
      };

      const typeName = (value) =>
        fireEvent.change(screen.getByTestId("confirm-delete-source-name"), { target: { value } });

      it("forgets a source with no targets, only after its folder name is typed", async () => {
        serveSource("/srv/cache", []);
        await openDialog("/srv/cache");
        expect(screen.getByTestId("delete-source-confirm")).toBeDisabled();
        typeName("cache");
        fireEvent.click(screen.getByTestId("delete-source-confirm"));

        await waitFor(() =>
          expect(axios.post).toHaveBeenCalledWith("/api/v1/sources/forget", { source: src("/srv/cache") }),
        );
        expect(axios.post).not.toHaveBeenCalledWith(expect.stringContaining("/sources/unassign"), expect.anything());
      });

      it("removes the source from every target, deleting data only where asked", async () => {
        serveSource("/Users/me", ["default", "offsite"]);
        await openDialog("/Users/me");
        fireEvent.click(screen.getByTestId("delete-target-check-offsite"));
        expect(screen.getByTestId("delete-source-confirm")).toBeDisabled();
        typeName("me");
        fireEvent.click(screen.getByTestId("delete-source-confirm"));

        await waitFor(() =>
          expect(axios.post).toHaveBeenCalledWith("/api/v1/sources/forget", { source: src("/Users/me") }),
        );
        expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/default/sources/unassign", {
          source: src("/Users/me"),
          keepSnapshots: true,
        });
        expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/offsite/sources/unassign", {
          source: src("/Users/me"),
          keepSnapshots: false,
        });
      });
    });
  });

  describe("target chips", () => {
    it("marks a target with no schedule by an uncolored asterisk, and one whose last verify did not finish by a warning triangle", async () => {
      axios.get.mockResolvedValue({
        data: sources({
          sources: [
            group("/Users/me", {
              lastSnapshot: {
                id: "s1",
                startTime: new Date(Date.now() - 3600e3).toISOString(),
                stats: { totalSize: 1e9 },
              },
              schedule: {},
            }),
          ],
        }),
      });
      axios.post.mockImplementation((url) =>
        Promise.resolve({
          data: url.includes("/sources/verifications")
            ? {
                verifications: [],
                attempts: [
                  {
                    repoId: "default",
                    source: "me@mac:/Users/me",
                    status: "CANCELED",
                    cancelReason: "no response from storage",
                    finishedAt: new Date().toISOString(),
                  },
                ],
              }
            : {},
        }),
      );
      renderPage();
      const chip = await screen.findByText("Default", { selector: ".nx-chip" });
      await waitFor(() => expect(within(chip).getByText("⚠")).toHaveClass("nx-chip-hint"));
      expect(within(chip).getByText("*")).toHaveClass("nx-chip-note");
      expect(chip).toHaveAttribute("title", expect.stringContaining("* No snapshot schedule set"));
      expect(chip).toHaveAttribute("title", expect.stringContaining("⚠ The last verify"));
    });

    it("shows a dashed 'unset' chip when a source has no target assigned", async () => {
      axios.get.mockResolvedValue({ data: sources({ sources: [{ source: src("/srv/cache"), repos: [] }] }) });
      renderPage();
      await waitFor(() => expect(screen.getByText("/srv/cache")).toBeInTheDocument());
      expect(screen.getByText("unset")).toHaveClass("nx-chip-unset");
    });

    it("renders each target's chip as plain, non-clickable text (the row itself carries the click)", async () => {
      renderPage();
      await waitFor(() => expect(screen.getByText("/Users/me")).toBeInTheDocument());
      expect(screen.getAllByText("Default", { selector: ".nx-chip" })[0].closest("a")).toBeNull();
    });
  });

  it("says what to do when nothing is backed up, and reports an error from Synchronize", async () => {
    axios.get.mockImplementation((url) =>
      Promise.resolve({
        data: url === "/api/v1/repos" ? { repos: [{ id: "r1", connected: true }] } : sources({ sources: [] }),
      }),
    );
    axios.post.mockRejectedValue({ message: "offline" });
    renderPage();
    await waitFor(() => expect(screen.getByText(/Nothing is backed up yet/)).toBeInTheDocument());
    fireEvent.click(screen.getByText("Synchronize"));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Not synchronized: offline"));
    // each connected target is synchronized on its own
    expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r1/repo/sync", {});
  });
});

describe("snapshot helpers", () => {
  it("formats upload progress, with a percentage only when the total is known and sensible", () => {
    expect(uploadProgress({ hashedBytes: 1e9, cachedBytes: 0 })).toBe("1 GB");
    expect(uploadProgress({ hashedBytes: 1e9, cachedBytes: 0, estimatedBytes: 4e9 })).toBe("1 GB / 4 GB 25%");
    expect(uploadProgress({ hashedBytes: 5e9, cachedBytes: 0, estimatedBytes: 4e9 })).toBe("5 GB / 4 GB");
    expect(uploadProgress(undefined)).toBe("");
  });

  it("flags a size jump over 25% and 100 MB, either way", () => {
    expect(sizeJump(1.3e12, 205e9)).toBeGreaterThan(1e12);
    expect(sizeJump(100e9, 205e9)).toBeLessThan(0);
    expect(sizeJump(206e9, 205e9)).toBeNull();
    expect(sizeJump(50e6, 10e6)).toBeNull();
    expect(sizeJump(5, 0)).toBeNull();
    expect(sizeJump(undefined, 5)).toBeNull();
  });
});
