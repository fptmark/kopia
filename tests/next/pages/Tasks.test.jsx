import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { Tasks } from "../../../src/next/pages/Tasks";
import { Task } from "../../../src/next/pages/Task";
import { taskQuery, taskStatus } from "../../../src/next/tasks";

vi.mock("axios");

const task = (id, over = {}) => ({
  id,
  kind: "Snapshot",
  description: "me@mac:/Users/me at 2026-10-23T17:00:00Z",
  status: "SUCCESS",
  startTime: "2026-10-23T17:00:00Z",
  endTime: "2026-10-23T17:05:00Z",
  failedFiles: 0,
  ...over,
});

const prefs = { pageSize: 25, bytesStringBase2: false };

const renderTasks = () => {
  const router = createMemoryRouter([{ path: "*", element: <Tasks /> }]);
  return render(
    <UIPreferencesContext.Provider value={prefs}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

describe("Tasks page", () => {
  beforeEach(() => {
    axios.get.mockReset();
    axios.post.mockReset().mockResolvedValue({ data: {} });
  });

  it("opens a finished snapshot in the snapshot browser and any other task on its own page", async () => {
    axios.get.mockResolvedValue({
      data: {
        history: true,
        total: 3,
        kinds: [],
        tasks: [
          task("a"),
          task("b", { status: "FAILED" }),
          task("c", { kind: "Maintenance", description: "Periodic maintenance" }),
        ],
      },
    });
    renderTasks();
    await waitFor(() => expect(screen.getAllByTestId("task-started")).toHaveLength(3));
    expect(screen.getAllByTestId("task-started").map((a) => a.getAttribute("href"))).toEqual([
      "/snapshots/of-task/a",
      "/tasks/b",
      "/tasks/c",
    ]);
  });

  it("lists tasks in words, with how each ended", async () => {
    axios.get.mockResolvedValue({
      data: {
        history: true,
        total: 3,
        kinds: ["Snapshot", "Maintenance"],
        tasks: [
          task("a"),
          task("b", { status: "FAILED", errorMessage: "dial tcp 10.0.0.2:22: connect: no route to host" }),
          task("c", { kind: "Maintenance", description: "Periodic maintenance", status: "SUCCESS", failedFiles: 6 }),
        ],
      },
    });
    renderTasks();
    await waitFor(() => expect(screen.getAllByTestId("task-started")).toHaveLength(3));

    expect(screen.getAllByText("Finished in 5 min")).toHaveLength(2);
    expect(screen.getByText(/Failed after 5 min/)).toBeInTheDocument();
    expect(screen.getByTestId("task-error-inline")).toHaveTextContent("connect: no route to host");
    expect(screen.getByText("periodic")).toBeInTheDocument();
    expect(screen.getByTestId("tasks-summary")).toHaveTextContent("Showing 3 of 3 tasks");
  });

  it("explains a failed task and the files a snapshot skipped", async () => {
    axios.get.mockImplementation((url) => {
      if (url.endsWith("/errors")) {
        return Promise.resolve({
          data: {
            errors: [{ path: "Library/Mail/x", error: "operation not permitted" }],
            source: "/Users/me",
            userName: "me",
            host: "mac",
          },
        });
      }
      return Promise.resolve({
        data: {
          history: true,
          total: 2,
          tasks: [task("b", { status: "FAILED", errorMessage: "no route to host" }), task("c", { failedFiles: 1 })],
        },
      });
    });
    renderTasks();
    await waitFor(() => expect(screen.getAllByTestId("task-status-button")).toHaveLength(2));

    fireEvent.click(screen.getAllByTestId("task-status-button")[0]);
    expect(screen.getByTestId("task-error-dialog")).toHaveTextContent("no route to host");
    fireEvent.click(screen.getByLabelText("Close"));

    fireEvent.click(screen.getAllByTestId("task-status-button")[1]);
    await waitFor(() => expect(screen.getByTestId("snapshot-errors")).toBeInTheDocument());
    expect(screen.getByText("operation not permitted")).toBeInTheDocument();
  });

  it("marks a passing Verify task that cleared a previous failure", async () => {
    axios.get.mockImplementation((url) => {
      if (url === "/api/v1/repos") {
        return Promise.resolve({ data: { repos: [{ id: "r1", connected: true }] } });
      }
      if (url === "/api/v1/repos/r1/verify/status") {
        return Promise.resolve({ data: { state: "ok", clearedTaskIds: ["a"] } });
      }
      return Promise.resolve({
        data: {
          history: true,
          total: 2,
          kinds: [],
          tasks: [
            task("a", {
              kind: "Verify",
              repoId: "r1",
              description: "Verify snapshot of /Applications from 2026-10-26 21:00 (30% of files)",
            }),
            task("b", {
              kind: "Verify",
              repoId: "r1",
              description: "Verify snapshot of /Users/me from 2026-10-27 09:00 (data it added)",
            }),
          ],
        },
      });
    });
    renderTasks();
    await waitFor(() => expect(screen.getByTestId("task-cleared-inline")).toBeInTheDocument());
    expect(screen.getByTestId("task-cleared-inline")).toHaveTextContent("cleared a previous failure");
    // only the task named in clearedTaskIds gets the note, not every passing Verify task
    expect(screen.getAllByTestId("task-cleared-inline")).toHaveLength(1);
  });

  it("flags a snapshot that found nothing changed, distinct from an ordinary one", async () => {
    axios.get.mockResolvedValue({
      data: {
        history: true,
        total: 2,
        kinds: [],
        tasks: [task("a", { counters: { "No changes": { value: 1 } } }), task("b")],
      },
    });
    renderTasks();
    await waitFor(() => expect(screen.getAllByTestId("task-started")).toHaveLength(2));

    expect(screen.getByText("no changes")).toBeInTheDocument();
  });

  it("asks the server for matches when a filter changes", async () => {
    axios.get.mockResolvedValue({ data: { history: true, total: 1, tasks: [task("a")] } });
    renderTasks();
    await waitFor(() => expect(screen.getByTestId("task-started")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Status"), { target: { value: "Failed" } });
    await waitFor(() =>
      expect(axios.get).toHaveBeenCalledWith("/api/v1/tasks-all", {
        params: expect.objectContaining({ status: "FAILED" }),
      }),
    );

    fireEvent.change(screen.getByLabelText("From date"), { target: { value: "2026-10-01" } });
    const lastQuery = () => axios.get.mock.calls.filter(([url]) => url === "/api/v1/tasks-all").at(-1)[1].params;
    await waitFor(() => expect(lastQuery().from).toMatch(/^2026-10-0[1-2]T/));
  });

  it("shows older tasks on request", async () => {
    axios.get.mockImplementation((url, opts) => {
      if (url !== "/api/v1/tasks-all") {
        return Promise.resolve({ data: {} });
      }
      return Promise.resolve({
        data: opts.params.before
          ? { tasks: [task("old", { description: "me@mac:/Old at 2026-10-01T10:00:00Z" })] }
          : { history: true, total: 2, tasks: [task("a")] },
      });
    });
    renderTasks();
    await waitFor(() => expect(screen.getByTestId("load-older-tasks")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("load-older-tasks"));
    await waitFor(() => expect(screen.getAllByTestId("task-started")).toHaveLength(2));
    expect(axios.get).toHaveBeenCalledWith("/api/v1/tasks-all", { params: expect.objectContaining({ before: "a" }) });
  });

  it("says what appears here when there are no tasks, and stops a running one", async () => {
    axios.get.mockResolvedValue({ data: { tasks: [] } });
    const { unmount } = renderTasks();
    await waitFor(() => expect(screen.getByText(/A list of tasks will appear here/)).toBeInTheDocument());
    unmount();

    axios.get.mockResolvedValue({ data: { tasks: [task("r", { status: "RUNNING", endTime: undefined })] } });
    renderTasks();
    await waitFor(() => expect(screen.getByText("Stop")).toBeInTheDocument());
    fireEvent.click(screen.getByText("Stop"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/tasks/r/cancel", {}));
  });

  it("labels the Src column with a source's last path segment, and ? for one no longer listed", async () => {
    axios.get.mockImplementation((url) => {
      if (url === "/api/v1/sources-all") {
        return Promise.resolve({
          data: { sources: [{ source: { userName: "me", host: "mac", path: "/Users/me" } }] },
        });
      }
      return Promise.resolve({
        data: {
          history: true,
          total: 3,
          kinds: [],
          tasks: [
            task("a"),
            task("b", { description: "me@mac:/Old at 2026-10-01T10:00:00Z" }),
            task("c", { kind: "Maintenance", description: "Periodic maintenance" }),
          ],
        },
      });
    });
    renderTasks();
    await waitFor(() => expect(screen.getAllByTestId("task-started")).toHaveLength(3));

    expect(screen.getByRole("link", { name: "me" })).toHaveAttribute(
      "href",
      "/snapshots/single-source?userName=me&host=mac&path=%2FUsers%2Fme",
    );
    const gone = screen.getByRole("link", { name: "?" });
    expect(gone).toHaveAttribute("href", "/snapshots/single-source?userName=me&host=mac&path=%2FOld");
    expect(gone).toHaveAttribute("title", expect.stringContaining("no longer listed"));
  });

  it("shows a running verify's progress, the same bar as the Snapshots page", async () => {
    axios.get.mockResolvedValue({
      data: {
        tasks: [
          task("v", {
            kind: "Verify",
            status: "RUNNING",
            endTime: undefined,
            progressInfo: "reading the snapshot back",
            counters: { "Files checked": { value: 25 }, "Total files": { value: 100 } },
          }),
        ],
      },
    });
    renderTasks();
    await waitFor(() => expect(screen.getByTestId("task-verify-progress")).toBeInTheDocument());
    expect(screen.getByTestId("task-verify-progress")).toHaveTextContent("reading the snapshot back");
    expect(screen.getByLabelText("Verification progress")).toHaveAttribute("aria-valuenow", "25");
  });
});

describe("Future tasks tab", () => {
  const upcoming = (over = {}) => ({
    time: "2026-10-30T09:00:00Z",
    kind: "Snapshot",
    source: { userName: "me", host: "mac", path: "/Users/me" },
    ...over,
  });

  beforeEach(() => {
    axios.get.mockReset().mockImplementation((url, opts) => {
      if (url === "/api/v1/tasks/upcoming") {
        return Promise.resolve({ data: { tasks: [upcoming()], limit: opts?.params?.limit } });
      }
      return Promise.resolve({ data: { tasks: [] } });
    });
  });

  it("asks for the next 10 by default, and links each row to its source's policy", async () => {
    renderTasks();
    fireEvent.click(screen.getByTestId("tab-future"));
    await waitFor(() => expect(screen.getByTestId("future-task-source")).toBeInTheDocument());
    expect(axios.get).toHaveBeenCalledWith("/api/v1/tasks/upcoming", { params: { limit: 10 } });
    // the Kind filter offers "Snapshot" too, so look in the task's own row
    expect(screen.getByTestId("future-task-source").closest("tr")).toHaveTextContent("Snapshot");
    expect(screen.getByTestId("future-task-source")).toHaveAttribute(
      "href",
      "/policies/edit?userName=me&host=mac&path=%2FUsers%2Fme",
    );
  });

  it("re-asks with a bigger limit when Show changes", async () => {
    renderTasks();
    fireEvent.click(screen.getByTestId("tab-future"));
    await waitFor(() => expect(screen.getByTestId("future-task-source")).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText("How many upcoming tasks to show"), { target: { value: "50" } });
    await waitFor(() => expect(axios.get).toHaveBeenCalledWith("/api/v1/tasks/upcoming", { params: { limit: 50 } }));
  });

  it("says so when nothing is scheduled", async () => {
    axios.get
      .mockReset()
      .mockImplementation((url) =>
        Promise.resolve({ data: url === "/api/v1/tasks/upcoming" ? { tasks: [] } : { tasks: [] } }),
      );
    renderTasks();
    fireEvent.click(screen.getByTestId("tab-future"));
    await waitFor(() => expect(screen.getByText(/Nothing is scheduled/)).toBeInTheDocument());
  });
});

describe("task helpers", () => {
  it("builds the query from the filters", () => {
    expect(taskQuery({ status: "All", kind: "All", search: "", from: "", to: "" })).toEqual({ limit: 100 });
    const q = taskQuery({ status: "Failed", kind: "Snapshot", search: "dial", from: "2026-10-01", to: "2026-10-02" });
    expect(q).toMatchObject({ limit: 100, status: "FAILED", kind: "Snapshot", q: "dial" });
    expect(new Date(q.from).getTime()).toBeLessThan(new Date(q.to).getTime());
  });

  it("gives each status its kind of badge", () => {
    expect(taskStatus(task("x")).kind).toBe("ok");
    expect(taskStatus(task("x", { failedFiles: 2 })).kind).toBe("warning");
    expect(taskStatus(task("x", { status: "FAILED" })).kind).toBe("error");
    expect(taskStatus(task("x", { status: "CANCELED" })).kind).toBe("neutral");
    expect(taskStatus(task("x", { status: "RUNNING", endTime: undefined })).kind).toBe("running");
  });
});

describe("Task page", () => {
  const renderTask = () => {
    const router = createMemoryRouter([{ path: "/tasks/:tid", element: <Task /> }], {
      initialEntries: ["/tasks/t1"],
    });
    return render(
      <UIPreferencesContext.Provider value={prefs}>
        <RouterProvider router={router} />
      </UIPreferencesContext.Provider>,
    );
  };

  const serve = (t, extra = {}) =>
    axios.get.mockImplementation((url) => {
      if (url.endsWith("/logs")) {
        return Promise.resolve({ data: { logs: [{ ts: 1790000000, level: "info", msg: "snapshotting", mod: "x" }] } });
      }
      if (url.endsWith("/errors")) {
        return Promise.resolve({ data: extra.errors ?? { errors: [] } });
      }
      if (url.startsWith("/api/v1/repos/r1/snapshots?")) {
        return Promise.resolve({ data: extra.history ?? { snapshots: [] } });
      }
      return Promise.resolve({ data: t });
    });

  beforeEach(() => {
    axios.get.mockReset();
    axios.post.mockReset().mockResolvedValue({ data: {} });
  });

  it("shows a finished task's counters as a Files/Bytes-by-category matrix, plus log on click", async () => {
    serve(
      task("t1", {
        counters: {
          "Hashed Files": { value: 1234 },
          "Hashed Bytes": { value: 5e9, units: "bytes" },
          "Excluded Directories": { value: 3 },
          Errors: { value: 2, level: "error" },
          Zero: { value: 0 },
        },
      }),
    );
    renderTask();
    await waitFor(() => expect(screen.getByText("Task succeeded after 5 min.")).toBeInTheDocument());

    // the matrix: one "Hashed" column, Files/Bytes rows
    expect(screen.getByText("Hashed")).toBeInTheDocument();
    expect(screen.getByText("1,234")).toBeInTheDocument();
    expect(screen.getByText("5 GB")).toBeInTheDocument();

    // doesn't fit the <Category> Files/Bytes shape: falls to the plain counter list instead
    expect(screen.getByText("Excluded Directories")).toBeInTheDocument();
    expect(screen.getByText("Errors")).toBeInTheDocument();
    expect(screen.getByText("2")).toBeInTheDocument();

    expect(screen.queryByText("Zero")).not.toBeInTheDocument();

    // the log is hidden until asked for
    expect(screen.queryByText(/snapshotting/)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show log" }));
    await waitFor(() => expect(screen.getByText(/snapshotting/)).toBeInTheDocument());
  });

  it("explains a failure, with the hint for a known cause", async () => {
    serve(task("t1", { status: "FAILED", errorMessage: "dial tcp: connect: no route to host" }));
    renderTask();
    await waitFor(() => expect(screen.getByTestId("task-error")).toBeInTheDocument());
    expect(screen.getByTestId("task-error")).toHaveTextContent("Local Network permission");
  });

  it("offers the failed files of a snapshot", async () => {
    serve(task("t1"), { errors: { errors: [{ path: "a/b", error: "permission denied" }], source: "/Users/me" } });
    renderTask();
    await waitFor(() =>
      expect(screen.getByTestId("failed-files-summary")).toHaveTextContent("1 file could not be backed up"),
    );
    fireEvent.click(screen.getByTestId("show-failed-files"));
    expect(screen.getByTestId("snapshot-errors")).toBeInTheDocument();
  });

  it("lists the ignored failures when every one is ignored, instead of an empty dialog", async () => {
    serve(task("t1"), {
      errors: {
        source: "/Users/me",
        errors: [
          { path: "Library/Duet/a", error: "unable to open file: operation not permitted", ignored: true },
          { path: "Library/Duet/b", error: "unable to open file: operation not permitted", ignored: true },
        ],
      },
    });
    renderTask();
    await waitFor(() => expect(screen.getByTestId("failed-files-summary")).toHaveTextContent("2 ignored."));
    expect(screen.getByTestId("failed-files-summary")).not.toHaveTextContent("could not be backed up");
    fireEvent.click(screen.getByTestId("show-failed-files"));
    expect(screen.getByText("2 errors ignored")).toBeInTheDocument();
    expect(screen.getByTestId("ignored-errors")).toHaveTextContent("Library/Duet");
    expect(screen.queryByText("Ignore")).not.toBeInTheDocument();
  });

  it("links a snapshot task to the snapshot it made", async () => {
    serve(task("t1", { repoId: "r1" }), {
      errors: { errors: [], source: "/Users/me", userName: "me", host: "mac", snapshotId: "s2" },
      history: {
        snapshots: [
          { id: "s1", rootID: "kold", startTime: "2026-10-26T13:00:00Z" },
          { id: "s2", rootID: "knew", startTime: "2026-10-26T14:00:00Z" },
        ],
      },
    });
    renderTask();
    const view = await screen.findByText("View snapshot");
    expect(view.closest("a")).toHaveAttribute("href", "/snapshots/dir/knew?repo=r1");
  });

  it("has no snapshot link for a task that made no snapshot", async () => {
    serve(task("t1"), { errors: { errors: [], source: "/Users/me", userName: "me", host: "mac" } });
    renderTask();
    await waitFor(() => expect(screen.getByText("Task succeeded after 5 min.")).toBeInTheDocument());
    expect(screen.queryByRole("link", { name: "View snapshot" })).not.toBeInTheDocument();
  });

  it("can stop a running task", async () => {
    serve(task("t1", { status: "RUNNING", endTime: undefined, progressInfo: "10 files" }));
    renderTask();
    await waitFor(() => expect(screen.getByText(/Running for/)).toBeInTheDocument());
    fireEvent.click(screen.getAllByText("Stop")[0]);
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/tasks/t1/cancel", {}));
  });

  describe("waiting verifies", () => {
    const queued = {
      repoId: "nas",
      snapshotId: "s2",
      mode: "sample",
      percent: 35,
      userName: "me",
      host: "mac",
      path: "/Users/me",
      snapshotTime: "2026-10-23T16:00:00Z",
      queuedAt: "2026-10-23T17:10:00Z",
      waitingFor: "/Users/me/Downloads",
    };

    const serve = (queuedList) =>
      axios.get.mockImplementation((url) => {
        if (url === "/api/v1/verifies/queued") {
          return Promise.resolve({ data: { queued: queuedList } });
        }
        if (url.startsWith("/api/v1/repos")) {
          return Promise.resolve({ data: { repos: [{ id: "nas", displayName: "NAS" }] } });
        }
        return Promise.resolve({ data: { history: true, total: 1, tasks: [task("a")] } });
      });

    it("lists a verify that is waiting for its turn, and what it waits for", async () => {
      serve([queued]);
      renderTasks();
      await waitFor(() => expect(screen.getByTestId("waiting-verifies")).toBeInTheDocument());

      const panel = within(screen.getByTestId("waiting-verifies"));
      expect(panel.getByText("Waiting")).toBeInTheDocument();
      expect(panel.getByText(/35% of files/)).toBeInTheDocument();
      expect(panel.getByText(/waiting for the verify of \/Users\/me\/Downloads/)).toBeInTheDocument();
      expect(panel.getByText("NAS")).toBeInTheDocument();
    });

    it("takes it out of the line when canceled", async () => {
      serve([queued]);
      renderTasks();
      await waitFor(() => expect(screen.getByTestId("cancel-queued-verify")).toBeInTheDocument());

      fireEvent.click(screen.getByTestId("cancel-queued-verify"));
      await waitFor(() =>
        expect(axios.post).toHaveBeenCalledWith("/api/v1/verifies/queued/cancel", {
          repoId: "nas",
          snapshotId: "s2",
          mode: "sample",
          percent: 35,
        }),
      );
    });

    it("shows nothing when no verify is waiting", async () => {
      serve([]);
      renderTasks();
      await waitFor(() => expect(screen.getAllByTestId("task-started")).toHaveLength(1));
      expect(screen.queryByTestId("waiting-verifies")).not.toBeInTheDocument();
    });
  });
});
