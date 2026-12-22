import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { UIPreferencesContext } from "../../src/contexts/UIPreferencesContext";
import { Databases } from "../../src/next/preferences/Databases";

vi.mock("axios");

const databases = [
  {
    name: "config",
    path: "/data/kopia-config.db",
    sizeBytes: 90000,
    walBytes: 0,
    freeBytes: 4096,
    pageSize: 4096,
    pages: 22,
    schemaVersion: 15,
    journalMode: "wal",
    tables: [{ name: "repos", rows: 3 }],
    backup: { path: "/data/config.backup.sqlite", exists: true, sizeBytes: 88000, modifiedAt: "2026-12-22T10:00:00Z" },
  },
  {
    name: "ops",
    path: "/data/kopia-ops.db",
    sizeBytes: 5000000,
    walBytes: 120000,
    freeBytes: 1000000,
    pageSize: 4096,
    pages: 1220,
    schemaVersion: 20,
    journalMode: "wal",
    tables: [{ name: "tasks", rows: 1500 }],
    backup: { path: "/data/ops.backup.sqlite", exists: false, sizeBytes: 0, modifiedAt: "0001-01-01T00:00:00Z" },
    retentionDays: 90,
  },
];

function renderTab() {
  render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <Databases />
    </UIPreferencesContext.Provider>,
  );
}

describe("Preferences: Databases", () => {
  beforeEach(() => {
    axios.get.mockReset().mockResolvedValue({ data: { databases } });
    axios.post.mockReset();
  });

  it("shows where each database is, how big, what is in it and its backup copy", async () => {
    renderTab();
    await waitFor(() => expect(screen.getByText("/data/kopia-ops.db")).toBeInTheDocument());

    expect(screen.getByText("/data/kopia-config.db")).toBeInTheDocument();
    expect(screen.getByText("Configuration database")).toBeInTheDocument();
    expect(screen.getByText("Operations database")).toBeInTheDocument();
    expect(screen.getByText("v20")).toBeInTheDocument();
    expect(screen.getByText("90 days")).toBeInTheDocument();

    expect(within(screen.getByTestId("backup-config")).getByText("/data/config.backup.sqlite")).toBeInTheDocument();
    expect(within(screen.getByTestId("backup-ops")).getByText("not written yet")).toBeInTheDocument();
    expect(screen.getByText("tasks")).toBeInTheDocument();
  });

  it("compacts only after confirming, and reports the size before and after", async () => {
    axios.post.mockResolvedValue({ data: { beforeBytes: 5120000, afterBytes: 4000000 } });
    renderTab();
    await waitFor(() => expect(screen.getByTestId("compact-ops")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("compact-ops"));
    await waitFor(() => expect(screen.getByText(/No data is removed/)).toBeInTheDocument());
    expect(axios.post).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/databases/compact?db=ops", {}));
    await waitFor(() => expect(screen.getByText(/5.1 MB to 4 MB/)).toBeInTheDocument());
  });

  it("checks a database and says when it is not sound", async () => {
    axios.post.mockResolvedValue({ data: { problems: ["page 7 is never used"] } });
    renderTab();
    await waitFor(() => expect(screen.getByTestId("check-config")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("check-config"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/databases/check?db=config", {}));
    await waitFor(() => expect(screen.getByText(/has 1 problem: page 7 is never used/)).toBeInTheDocument());
  });
});
