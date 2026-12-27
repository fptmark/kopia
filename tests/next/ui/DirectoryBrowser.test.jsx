import React from "react";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { DirectoryBrowseButton } from "../../../src/next/ui/DirectoryBrowser";

vi.mock("axios");

const listing = (path) => ({ path, parent: "/Users", entries: [{ name: "Loan", path: path + "/Loan" }] });

describe("DirectoryBrowseButton", () => {
  beforeEach(() => {
    axios.post.mockReset().mockImplementation((url, body) => {
      if (url === "/api/v1/paths/create") {
        return Promise.resolve({ data: { path: body.parent + "/" + body.name } });
      }
      return Promise.resolve({ data: listing(body.path || "/Users/me") });
    });
  });

  it("has no New folder control unless asked", async () => {
    render(<DirectoryBrowseButton onSelect={vi.fn()} />);
    fireEvent.click(screen.getByTitle("Browse for a directory"));
    await waitFor(() => expect(screen.getByText("Loan")).toBeInTheDocument());
    expect(screen.queryByTestId("new-folder")).not.toBeInTheDocument();
  });

  it("creates a folder in the folder being viewed, opens it, and selects it", async () => {
    const onSelect = vi.fn();
    render(<DirectoryBrowseButton canCreate onSelect={onSelect} />);
    fireEvent.click(screen.getByTitle("Browse for a directory"));
    await waitFor(() => expect(screen.getByText("Loan")).toBeInTheDocument());

    fireEvent.click(screen.getByTestId("new-folder"));
    expect(screen.getByTestId("new-folder-create")).toBeDisabled();
    fireEvent.change(screen.getByTestId("new-folder-name"), { target: { value: "backups" } });
    fireEvent.click(screen.getByTestId("new-folder-create"));

    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/paths/create", { parent: "/Users/me", name: "backups" }),
    );
    // it is now the folder being viewed
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/paths/list", { path: "/Users/me/backups" }));
    fireEvent.click(screen.getByText("Select This Folder"));
    expect(onSelect).toHaveBeenCalledWith("/Users/me/backups");
  });
});
