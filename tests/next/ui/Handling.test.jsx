import React from "react";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { HandlingBadge } from "../../../src/next/ui/Handling";

vi.mock("axios");

const none = { path: "/Users/me/a.txt", excluded: false, ignored: false };
const exclExact = {
  path: "/Users/me/Config/x.cache",
  excluded: true,
  excludePattern: "/Config/x.cache",
  excludeRuleIds: ["e1"],
  excludeExact: true,
  ignored: false,
};
const exclBroad = {
  path: "/Users/me/Projects/a/node_modules",
  excluded: true,
  excludePattern: "node_modules/",
  excludeRuleIds: ["e2"],
  excludeExact: false,
  ignored: false,
};
const ignExact = {
  path: "/Users/me/Notes/private.db",
  excluded: false,
  ignored: true,
  ignorePattern: "/Notes/private.db",
  ignoreRuleIds: ["i1"],
  ignoreExact: true,
};

beforeEach(() => {
  axios.get.mockReset().mockResolvedValue({ data: {} });
  axios.post.mockReset().mockResolvedValue({ data: {} });
  axios.delete.mockReset().mockResolvedValue({ data: {} });
});

describe("HandlingBadge", () => {
  it("renders nothing until status has loaded", () => {
    const { container } = render(<HandlingBadge source="/Users/me" path={none.path} status={undefined} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("labels the badge by current status", () => {
    render(<HandlingBadge source="/Users/me" path={exclExact.path} status={exclExact} />);
    expect(screen.getByText("Excluded")).toBeInTheDocument();
  });
});

describe("HandlingDialog", () => {
  it("adds an Exclude rule for a plain object, pre-filled with its exact pattern", async () => {
    const onChange = vi.fn();
    render(<HandlingBadge source="/Users/me" path={none.path} status={none} onChange={onChange} />);
    fireEvent.click(screen.getByText("Handling"));

    expect(screen.queryByLabelText("Pattern")).not.toBeInTheDocument(); // not shown until Exclude/Ignore picked
    fireEvent.click(screen.getByLabelText("Exclude from backup"));
    expect(screen.getByLabelText("Pattern")).toHaveValue("/a.txt");

    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions", {
        rules: [{ source: "/Users/me", pattern: "/a.txt" }],
        addedBy: "manual",
      }),
    );
    await waitFor(() => expect(onChange).toHaveBeenCalled());
  });

  it("escapes a real name's own gitignore-special characters in the pre-filled pattern", async () => {
    const bracketed = { path: "/Users/me/Library/Mail/[Gmail].mbox/Quote.pdf", excluded: false, ignored: false };
    render(<HandlingBadge source="/Users/me" path={bracketed.path} status={bracketed} />);
    fireEvent.click(screen.getByText("Handling"));
    fireEvent.click(screen.getByLabelText("Exclude from backup"));

    expect(screen.getByLabelText("Pattern")).toHaveValue("/Library/Mail/\\[Gmail].mbox/Quote.pdf");

    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions", {
        rules: [{ source: "/Users/me", pattern: "/Library/Mail/\\[Gmail].mbox/Quote.pdf" }],
        addedBy: "manual",
      }),
    );
  });

  it("switching to Ignore removes an exact Exclude rule underneath", async () => {
    render(<HandlingBadge source="/Users/me" path={exclExact.path} status={exclExact} />);
    fireEvent.click(screen.getByText("Excluded"));
    fireEvent.click(screen.getByLabelText("Ignore errors"));
    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/ignored-errors", expect.any(Object)));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/exclusions/e1"));
  });

  it("blocks clearing a broad-covered side and names the rule", async () => {
    render(<HandlingBadge source="/Users/me" path={exclBroad.path} status={exclBroad} />);
    fireEvent.click(screen.getByText("Excluded"));
    fireEvent.click(screen.getByLabelText("None"));

    expect(screen.getByTestId("handling-blocked")).toHaveTextContent("node_modules/");
    expect(screen.getByTestId("confirm")).toBeDisabled();
  });

  it("layers Ignore over a broad Exclude with a note instead of blocking", async () => {
    render(<HandlingBadge source="/Users/me" path={exclBroad.path} status={exclBroad} />);
    fireEvent.click(screen.getByText("Excluded"));
    fireEvent.click(screen.getByLabelText("Ignore errors"));

    expect(screen.queryByTestId("handling-blocked")).not.toBeInTheDocument();
    expect(screen.getByTestId("confirm")).not.toBeDisabled();
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/ignored-errors", expect.any(Object)));
  });

  it("a clean exact-to-exact swap removes the old ignore rule when excluding", async () => {
    render(<HandlingBadge source="/Users/me" path={ignExact.path} status={ignExact} />);
    fireEvent.click(screen.getByText("Errors ignored"));
    fireEvent.click(screen.getByLabelText("Exclude from backup"));
    fireEvent.click(screen.getByTestId("confirm"));

    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/exclusions", expect.any(Object)));
    await waitFor(() => expect(axios.delete).toHaveBeenCalledWith("/api/v1/ignored-errors/i1"));
  });
});
