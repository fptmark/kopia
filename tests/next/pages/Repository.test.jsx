import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { NextContext } from "../../../src/next/context";
import { Repository } from "../../../src/next/pages/Repository";
import { repoFacts } from "../../../src/next/repository";

vi.mock("axios");
vi.mock("../../../src/components/SetupRepository", () => ({ SetupRepository: () => <div>setup wizard</div> }));

const connectedStatus = (over = {}) => ({
  connected: true,
  description: "Repository in SFTP",
  username: "me",
  hostname: "mac",
  storage: "sftp",
  encryption: "AES256-GCM-HMAC-SHA256",
  hash: "BLAKE2B-256-128",
  splitter: "DYNAMIC-4M-BUZHASH",
  formatVersion: "3",
  eccOverheadPercent: 0,
  supportsContentCompression: true,
  configFile: "/Users/me/repository.config",
  ...over,
});

const shell = { repoConnected: true, repoDescription: "", runningTasks: 0, refreshRepo: vi.fn() };

const renderPage = () => {
  const router = createMemoryRouter([{ path: "*", element: <Repository /> }]);
  return render(
    <NextContext.Provider value={shell}>
      <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
        <RouterProvider router={router} />
      </UIPreferencesContext.Provider>
    </NextContext.Provider>,
  );
};

/** Mocks GET /api/v1/repos plus every per-repo scoped route, keyed by repo id. statusById's own keys decide
 * which repos the registry lists. */
const serve = (statusById, { usageById = {}, healthById = {}, displayNameById = {} } = {}) => {
  axios.get.mockImplementation((url) => {
    if (url === "/api/v1/repos") {
      return Promise.resolve({
        data: {
          repos: Object.keys(statusById).map((id) => ({
            id,
            displayName: displayNameById[id] || "",
            configFile: `/cfg/${id}/repository.config`,
            connected: !!statusById[id].connected,
          })),
        },
      });
    }
    const m = url.match(/^\/api\/v1\/repos\/([^/]+)\/(.*)$/);
    if (!m) {
      return Promise.resolve({ data: { logs: [] } });
    }
    const [, id, rest] = m;
    if (rest.startsWith("repo/status")) {
      return Promise.resolve({ data: statusById[id] });
    }
    if (rest.startsWith("repo/storage-usage")) {
      return Promise.resolve({ data: usageById[id] || { blobCount: 0, totalBytes: 0 } });
    }
    if (rest.startsWith("repo/content-stats")) {
      return Promise.resolve({ data: {} });
    }
    if (rest.startsWith("repo/pending-delete")) {
      return Promise.resolve({ data: {} });
    }
    if (rest.startsWith("verify/status")) {
      return Promise.resolve({ data: healthById[id] || { state: "ok", checks: [] } });
    }
    return Promise.resolve({ data: { logs: [] } });
  });
};

describe("Targets page", () => {
  beforeEach(() => {
    shell.refreshRepo.mockReset();
    axios.get.mockReset();
    axios.post.mockReset().mockResolvedValue({ data: {} });
    axios.delete.mockReset().mockResolvedValue({ data: {} });
    axios.patch.mockReset().mockResolvedValue({ data: {} });
  });

  it("offers the setup wizard when nothing is registered yet", async () => {
    serve({});
    renderPage();
    await waitFor(() => expect(screen.getByText("setup wizard")).toBeInTheDocument());
  });

  it("lists each registered repo as its own row, named by its own display name -- never its description", async () => {
    serve(
      {
        default: connectedStatus({ description: "Repository in SFTP" }),
        repo2: connectedStatus({ description: "Second Test Repo", username: "x", hostname: "y" }),
      },
      { displayNameById: { default: "Fulcrum NAS", repo2: "Offsite S3" } },
    );
    renderPage();
    await waitFor(() => expect(screen.getByText("Fulcrum NAS")).toBeInTheDocument());
    expect(screen.getByText("Offsite S3")).toBeInTheDocument();
    expect(screen.getAllByTestId("repository-row")).toHaveLength(2);

    // the description is a separate field, never substituted for the name -- shown once expanded
    fireEvent.click(screen.getByText("Fulcrum NAS").closest("tr"));
    expect(screen.getByLabelText("Description")).toHaveValue("Repository in SFTP");
  });

  it("expands one row's description and facts without affecting the other", async () => {
    serve({
      default: connectedStatus({ description: "Repository in SFTP" }),
      repo2: connectedStatus({ description: "Second Test Repo", configFile: "/cfg/repo2/repository.config" }),
    });
    renderPage();
    await waitFor(() => expect(screen.getAllByTestId("repository-row")).toHaveLength(2));

    const [first, second] = screen.getAllByTestId("repository-row");
    fireEvent.click(first);
    expect(screen.getByLabelText("Description")).toHaveValue("Repository in SFTP");
    fireEvent.click(first); // collapse it again
    expect(screen.queryByLabelText("Description")).not.toBeInTheDocument();

    fireEvent.click(second);
    expect(screen.getByLabelText("Description")).toHaveValue("Second Test Repo");
  });

  it("saves a new description for the right target", async () => {
    serve({ default: connectedStatus() });
    axios.post.mockResolvedValue({ data: { description: "New" } });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("repository-row")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("repository-row"));

    expect(screen.getByTestId("update-description")).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Description"), { target: { value: "New" } });
    fireEvent.click(screen.getByTestId("update-description"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/default/repo/description", { description: "New" }),
    );
    await waitFor(() => expect(shell.refreshRepo).toHaveBeenCalled());
  });

  it("shows the last storage size, scoped to its own target, and rescans on request", async () => {
    serve(
      { default: connectedStatus() },
      { usageById: { default: { blobCount: 1234, totalBytes: 148e9, computedAt: "2026-10-23T10:00:00Z", running: false } } },
    );
    renderPage();
    await waitFor(() => expect(screen.getByTestId("size-on-disk")).toHaveTextContent("148 GB"));

    fireEvent.click(screen.getByTestId("rescan-storage"));
    await waitFor(() =>
      expect(axios.get).toHaveBeenCalledWith("/api/v1/repos/default/repo/storage-usage?refresh=true"),
    );
  });

  it("shows a target still connecting, and can cancel it", async () => {
    serve({ default: { connected: false, initTaskID: "init1" } });
    renderPage();
    await waitFor(() => expect(screen.getByText("Connecting to the repository")).toBeInTheDocument());
    fireEvent.click(screen.getByText("Cancel connection"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/tasks/init1/cancel", {}));
  });

  it("shows the health checks and runs a full check, scoped to its own target", async () => {
    serve({ default: connectedStatus() }, {
      healthById: {
        default: {
          state: "failing",
          since: "2026-10-23T10:00:00Z",
          checks: [{ name: "Snapshots are recent", ok: false, detail: "3 h old" }],
        },
      },
    });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("repository-row")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("repository-row"));

    await waitFor(() => expect(screen.getByText("Problems found")).toBeInTheDocument());
    expect(screen.getByText("Snapshots are recent")).toBeInTheDocument();

    fireEvent.click(screen.getByText("Run full check now"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/repos/default/verify/run", {}));
  });

  it("removes a target after confirming, and never touches its data", async () => {
    serve(
      {
        default: connectedStatus({ description: "Repository in SFTP" }),
        repo2: connectedStatus({ description: "Second Test Repo" }),
      },
      { displayNameById: { default: "Fulcrum NAS", repo2: "Offsite S3" } },
    );
    renderPage();
    await waitFor(() => expect(screen.getAllByTestId("remove-target")).toHaveLength(2));

    const row = screen.getByText("Offsite S3").closest("tr");
    fireEvent.click(within(row).getByTestId("remove-target"));
    expect(axios.delete).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/repos/repo2"));
    await waitFor(() => expect(shell.refreshRepo).toHaveBeenCalled());
  });

  it("shows a registered-but-disconnected target as its own row, with only Remove available", async () => {
    serve({
      default: connectedStatus(),
      repo2: { connected: false },
    });
    renderPage();
    await waitFor(() => expect(screen.getByText("not connected")).toBeInTheDocument());
    const row = screen.getByText("not connected").closest("tr");
    expect(within(row).getByTestId("remove-target")).toBeInTheDocument();
  });

  it("adds a target and reloads the list", async () => {
    serve({ default: connectedStatus() });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("add-target")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("add-target"));
    fireEvent.change(screen.getByTestId("add-target-id"), { target: { value: "repo2" } });
    fireEvent.change(screen.getByTestId("add-target-display-name"), { target: { value: "Offsite S3" } });
    fireEvent.change(screen.getByTestId("add-target-config"), {
      target: { value: "/cfg/repo2/repository.config" },
    });
    expect(screen.getByTestId("add-target-submit")).not.toBeDisabled();

    fireEvent.click(screen.getByTestId("add-target-submit"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/repos", {
        id: "repo2",
        displayName: "Offsite S3",
        configFile: "/cfg/repo2/repository.config",
        password: "",
      }),
    );
    await waitFor(() => expect(shell.refreshRepo).toHaveBeenCalled());
    expect(screen.queryByTestId("add-target-submit")).not.toBeInTheDocument();
  });

  it("shows the error from a rejected Add Target without closing the dialog", async () => {
    serve({ default: connectedStatus() });
    axios.post.mockImplementation((url) =>
      url === "/api/v1/repos"
        ? Promise.reject({ response: { data: { message: "repo id already registered" } } })
        : Promise.resolve({ data: {} }),
    );
    renderPage();
    await waitFor(() => expect(screen.getByTestId("add-target")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("add-target"));
    fireEvent.change(screen.getByTestId("add-target-id"), { target: { value: "default" } });
    fireEvent.change(screen.getByTestId("add-target-display-name"), { target: { value: "Default" } });
    fireEvent.change(screen.getByTestId("add-target-config"), { target: { value: "/cfg/x" } });
    fireEvent.click(screen.getByTestId("add-target-submit"));

    await waitFor(() => expect(screen.getByText("repo id already registered")).toBeInTheDocument());
    expect(screen.getByTestId("add-target-submit")).toBeInTheDocument();
  });

  it("requires a display name before Add Target can be submitted", async () => {
    serve({ default: connectedStatus() });
    renderPage();
    await waitFor(() => expect(screen.getByTestId("add-target")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("add-target"));
    fireEvent.change(screen.getByTestId("add-target-id"), { target: { value: "repo2" } });
    fireEvent.change(screen.getByTestId("add-target-config"), { target: { value: "/cfg/x" } });
    expect(screen.getByTestId("add-target-submit")).toBeDisabled();

    fireEvent.change(screen.getByTestId("add-target-display-name"), { target: { value: "Offsite S3" } });
    expect(screen.getByTestId("add-target-submit")).not.toBeDisabled();
  });

  it("renames a target inline and reloads the list", async () => {
    serve(
      { default: connectedStatus() },
      { displayNameById: { default: "Default" } },
    );
    renderPage();
    await waitFor(() => expect(screen.getByText("Default")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("rename-target"));
    fireEvent.change(screen.getByTestId("rename-target-input"), { target: { value: "Fulcrum NAS" } });
    fireEvent.click(screen.getByTestId("rename-target-save"));

    await waitFor(() =>
      expect(axios.patch).toHaveBeenCalledWith("/api/v1/repos/default", { displayName: "Fulcrum NAS" }),
    );
    await waitFor(() => expect(shell.refreshRepo).toHaveBeenCalled());
  });
});

describe("repository helpers", () => {
  it("lists the facts of a repository, or just the URL of a server", () => {
    expect(repoFacts({ apiServerURL: "https://x" })).toEqual([["Server URL", "https://x"]]);
    const f = Object.fromEntries(repoFacts(connectedStatus({ eccOverheadPercent: 2, ecc: "RS" })));
    expect(f["Error correction"]).toBe("RS 2%");
    expect(f["Internal compression"]).toBe("yes");
    expect(Object.fromEntries(repoFacts(connectedStatus()))["Error correction"]).toBe("Disabled");
  });
});
