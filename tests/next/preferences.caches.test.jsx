import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { UIPreferencesContext } from "../../src/contexts/UIPreferencesContext";
import { Caches } from "../../src/next/preferences/Caches";

vi.mock("axios");

const folders = [
  { name: "contents", label: "File data", bytes: 5200000000, files: 78000, clearable: true },
  { name: "metadata", label: "Folder listings", bytes: 2000000000, files: 511, clearable: true },
  { name: "indexes", label: "Index", bytes: 140000000, files: 43, clearable: false },
];

const data = {
  caches: [
    {
      repoId: "default",
      name: "NAS",
      directory: "/Users/me/Library/Caches/kopia/26575c",
      bytes: 7340000000,
      contentLimitBytes: 5242880000,
      metadataLimitBytes: 5242880000,
      folders,
    },
    { repoId: "s3", name: "S3", directory: "", bytes: 0, folders: [] },
  ],
  unused: { directory: "/Users/me/Library/Caches/kopia", count: 8619, bytes: 850000000 },
};

function renderTab() {
  render(
    <UIPreferencesContext.Provider value={{ pageSize: 25, bytesStringBase2: false }}>
      <Caches />
    </UIPreferencesContext.Provider>,
  );
}

describe("Preferences: Caches", () => {
  beforeEach(() => {
    axios.get.mockReset().mockResolvedValue({ data });
    axios.post.mockReset();
  });

  it("shows each target's cache, its parts and its limits", async () => {
    renderTab();
    await waitFor(() => expect(screen.getByTestId("cache-default")).toBeInTheDocument());

    const nas = within(screen.getByTestId("cache-default"));
    expect(nas.getByText("/Users/me/Library/Caches/kopia/26575c")).toBeInTheDocument();
    expect(nas.getByText("File data")).toBeInTheDocument();
    expect(nas.getByText("Folder listings")).toBeInTheDocument();
    expect(nas.getByText("Index")).toBeInTheDocument();
    expect(nas.getByTestId("clear-default-contents")).toBeEnabled();
    expect(nas.queryByTestId("clear-default-indexes")).not.toBeInTheDocument(); // the repository opens against it

    expect(screen.getByText("This target keeps no cache.")).toBeInTheDocument();
  });

  it("clears the file data of one target only after confirming, and says what was freed", async () => {
    axios.post.mockResolvedValue({ data: { freedBytes: 5200000000 } });
    renderTab();
    await waitFor(() => expect(screen.getByTestId("clear-default-contents")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("clear-default-contents"));
    await waitFor(() => expect(screen.getByText(/Nothing on the target changes/)).toBeInTheDocument());
    expect(axios.post).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/caches/clear?repo=default&part=contents", {}));
    await waitFor(() => expect(screen.getByText(/5.2 GB freed/)).toBeInTheDocument());
  });

  it("deletes the unused cache folders after confirming", async () => {
    axios.post.mockResolvedValue({ data: { freedBytes: 850000000, removed: 8619 } });
    renderTab();
    await waitFor(() => expect(screen.getByTestId("unused-caches")).toBeInTheDocument());
    expect(screen.getByTestId("unused-caches")).toHaveTextContent("8.6K");

    fireEvent.click(screen.getByTestId("clear-unused"));
    await waitFor(() => expect(screen.getByText(/the caches of your targets are not touched/)).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/caches/clear-unused", {}));
  });

  it("shows no unused section when there is nothing left over", async () => {
    axios.get.mockResolvedValue({ data: { ...data, unused: { directory: "/x", count: 0, bytes: 0 } } });
    renderTab();
    await waitFor(() => expect(screen.getByTestId("cache-default")).toBeInTheDocument());
    expect(screen.queryByTestId("unused-caches")).not.toBeInTheDocument();
  });
});
