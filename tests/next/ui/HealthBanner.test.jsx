import React from "react";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { HealthBanner } from "../../../src/next/ui/HealthBanner";

vi.mock("axios");

const REPOS = [
  { id: "r1", displayName: "NAS", connected: true },
  { id: "r2", displayName: "S3", connected: true },
];
// only the second target has a snapshot that failed verification
const FAILING = {
  id: 7,
  snapshotId: "s9",
  source: "me@mac:/Users/me",
  mode: "new",
  badge: "2 files",
  detail: "2 files failed",
  finishedAt: "2026-12-26T10:00:00Z",
};

const serve = () => {
  axios.get.mockReset().mockImplementation((url) => {
    if (url === "/api/v1/repos") {
      return Promise.resolve({ data: { repos: REPOS } });
    }
    if (url === "/api/v1/repos/r1/verify/status") {
      return Promise.resolve({ data: { checks: [], failingSnapshots: [] } });
    }
    if (url === "/api/v1/repos/r2/verify/status") {
      return Promise.resolve({ data: { checks: [], failingSnapshots: [FAILING] } });
    }
    if (url === "/api/v1/repos/r2/snapshots/verifications/7/failures") {
      return Promise.resolve({
        data: { verification: FAILING, failures: [{ path: "/Users/me/a.bin", error: "missing" }] },
      });
    }
    return Promise.reject(new Error("unexpected " + url));
  });
  axios.post
    .mockReset()
    .mockImplementation((url) =>
      Promise.resolve({ data: url.endsWith("/verifications") ? { verifications: [], running: [] } : {} }),
    );
};

const renderBanner = () => {
  const router = createMemoryRouter([{ path: "*", element: <HealthBanner /> }]);
  return render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

describe("HealthBanner", () => {
  beforeEach(serve);

  it("shows a failing snapshot of any target, named by the target", async () => {
    renderBanner();
    const row = await screen.findByTestId("verify-banner-row");
    expect(row).toHaveTextContent("S3: /Users/me");
  });

  it("verifies it on the target it is on", async () => {
    renderBanner();
    await screen.findByTestId("verify-banner-row");
    fireEvent.click(screen.getByRole("button", { name: "Verify" }));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r2/snapshots/verify", {
        snapshotIds: ["s9"],
        mode: "new",
        percent: 100,
      }),
    );
  });

  it("clears it on the target it is on", async () => {
    renderBanner();
    await screen.findByTestId("verify-banner-row");
    fireEvent.click(screen.getByLabelText("Clear this failure"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/r2/verify/failing/dismiss", { ids: [7] }),
    );
  });

  it("reads the failed files from the target it is on", async () => {
    renderBanner();
    await screen.findByTestId("verify-banner-row");
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    expect(await screen.findByText("/Users/me/a.bin")).toBeInTheDocument();
  });
});
