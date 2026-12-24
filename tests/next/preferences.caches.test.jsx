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

  it("shows one summary row per target with its sizes, path and Clear buttons", async () => {
    renderTab();
    await waitFor(() => expect(screen.getByTestId("cache-default")).toBeInTheDocument());

    const nas = within(screen.getByTestId("cache-default"));
    expect(nas.getByText("NAS")).toBeInTheDocument();
    expect(nas.getByText("/Users/me/Library/Caches/kopia/26575c")).toBeInTheDocument();
    expect(nas.getByTitle("7,340,000,000 bytes")).toBeInTheDocument(); // total
    expect(nas.getByTitle("5,200,000,000 bytes")).toBeInTheDocument(); // file data
    expect(nas.getByTitle("2,000,000,000 bytes")).toBeInTheDocument(); // folder listings
    expect(nas.getByTestId("clear-default-contents")).toBeEnabled();
    expect(nas.getByTestId("clear-default-metadata")).toBeEnabled();
    expect(nas.queryByTestId("clear-default-indexes")).not.toBeInTheDocument(); // the repository opens against it

    const s3 = within(screen.getByTestId("cache-s3"));
    expect(s3.getByText("keeps no cache")).toBeInTheDocument();
    expect(s3.getByTestId("clear-s3-contents")).toBeDisabled();
  });

  it("drills into a target for its parts, limits and path, and back out", async () => {
    renderTab();
    await waitFor(() => expect(screen.getByTestId("details-default")).toBeInTheDocument());
    expect(screen.queryByTestId("cache-details-default")).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId("details-default"));
    const details = within(screen.getByTestId("cache-details-default"));
    expect(details.getByText("Index")).toBeInTheDocument(); // every part, not only the ones that can be cleared
    expect(details.getByText(/only for a mounted snapshot|kept only for a mounted snapshot/i)).toBeInTheDocument();
    expect(details.getByText("File data limit")).toBeInTheDocument();
    expect(details.getByText("Copy path")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("details-default"));
    expect(screen.queryByTestId("cache-details-default")).not.toBeInTheDocument();

    // a click on the row opens it too, but Clear does not
    fireEvent.click(screen.getByTestId("cache-default"));
    expect(screen.getByTestId("cache-details-default")).toBeInTheDocument();
  });

  it("says a target with no cache keeps none when drilled into", async () => {
    renderTab();
    await waitFor(() => expect(screen.getByTestId("details-s3")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("details-s3"));
    expect(screen.getAllByText("This target keeps no cache.").length).toBeGreaterThan(0);
  });

  it("clears the folder listings of one target after confirming", async () => {
    axios.post.mockResolvedValue({ data: { freedBytes: 2000000000 } });
    renderTab();
    await waitFor(() => expect(screen.getByTestId("clear-default-metadata")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("clear-default-metadata"));
    expect(screen.queryByTestId("cache-details-default")).not.toBeInTheDocument(); // Clear does not also open the row
    await waitFor(() => expect(screen.getByText(/Nothing on the target changes/)).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/caches/clear?repo=default&part=metadata", {}));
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

  it("adds up every target's cache", async () => {
    axios.get.mockResolvedValue({
      data: {
        caches: [
          ...data.caches,
          {
            repoId: "fs",
            name: "local FS",
            directory: "/Users/me/Library/Caches/kopia/373d",
            bytes: 1000,
            folders: [
              { name: "contents", label: "File data", bytes: 100, files: 1, clearable: true },
              { name: "metadata", label: "Folder listings", bytes: 400, files: 2, clearable: true },
              { name: "indexes", label: "Index", bytes: 500, files: 3, clearable: false },
            ],
          },
        ],
      },
    });
    renderTab();
    await waitFor(() => expect(screen.getByTestId("cache-totals")).toBeInTheDocument());

    const totals = within(screen.getByTestId("cache-totals"));
    expect(totals.getByTitle("7,340,001,000 bytes")).toBeInTheDocument(); // 7,340,000,000 + 1,000
    expect(totals.getByTitle("5,200,000,100 bytes")).toBeInTheDocument(); // file data
    expect(totals.getByTitle("2,000,000,400 bytes")).toBeInTheDocument(); // folder listings
    expect(totals.getByTitle("140,000,500 bytes")).toBeInTheDocument(); // index and the rest
  });
});
