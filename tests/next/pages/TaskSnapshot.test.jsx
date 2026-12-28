import React from "react";
import { render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter, useLocation } from "react-router";
import { TaskSnapshot } from "../../../src/next/pages/TaskSnapshot";

vi.mock("axios");

const Where = () => {
  const l = useLocation();
  return (
    <div data-testid="where">
      {l.pathname + (l.state?.snapshot ? " " + l.state.snapshot.id + "<" + l.state.snapshot.previousId : "")}
    </div>
  );
};

const renderIt = () => {
  const router = createMemoryRouter(
    [
      { path: "/snapshots/of-task/:tid", element: <TaskSnapshot /> },
      { path: "*", element: <Where /> },
    ],
    { initialEntries: ["/snapshots/of-task/t1"] },
  );
  return render(<RouterProvider router={router} />);
};

// the task ran against target r1 (unless repoId says otherwise)
const serve = (errors, snapshots = [], task = { id: "t1", repoId: "r1" }) =>
  axios.get.mockImplementation((url) =>
    Promise.resolve({
      data: String(url).endsWith("/errors") ? errors : String(url) === "/api/v1/tasks/t1" ? task : { snapshots },
    }),
  );

describe("TaskSnapshot", () => {
  beforeEach(() => axios.get.mockReset());

  it("opens the snapshot the task made, knowing which one came before it", async () => {
    serve({ errors: [], source: "/Users/me", userName: "me", host: "mac", snapshotId: "s2" }, [
      { id: "s1", rootID: "kold", startTime: "2026-10-26T13:00:00Z" },
      { id: "s2", rootID: "knew", startTime: "2026-10-26T14:00:00Z" },
    ]);
    renderIt();
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/snapshots/dir/knew s2<s1"));
    // the snapshot is looked up on the target the task ran against
    expect(axios.get).toHaveBeenCalledWith(expect.stringContaining("/api/v1/repos/r1/snapshots?"));
  });

  it("shows the task when it does not say which target it ran against", async () => {
    serve({ errors: [], source: "/Users/me", userName: "me", host: "mac", snapshotId: "s2" }, [], { id: "t1" });
    renderIt();
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/tasks/t1"));
  });

  it("shows the task when it made no snapshot", async () => {
    serve({ errors: [], source: "/Users/me", userName: "me", host: "mac" });
    renderIt();
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/tasks/t1"));
  });

  it("shows the task when the snapshot is no longer there", async () => {
    serve({ errors: [], source: "/Users/me", userName: "me", host: "mac", snapshotId: "gone" }, []);
    renderIt();
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent("/tasks/t1"));
  });
});
