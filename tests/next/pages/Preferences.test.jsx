import React from "react";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom";
import { describe, it, expect, vi, beforeEach } from "vitest";
import axios from "axios";
import { Link, MemoryRouter, RouterProvider, createMemoryRouter } from "react-router";
import { UIPreferencesContext } from "../../../src/contexts/UIPreferencesContext";
import { Preferences } from "../../../src/next/pages/Preferences";
import { About } from "../../../src/next/pages/About";
import { HealthBanner } from "../../../src/next/ui";
import { failuresLabel, newDestination } from "../../../src/next/notifications";

vi.mock("axios");
globalThis.__UI_VERSION__ = "custom-test";

const setters = () => ({
  setTheme: vi.fn(),
  setFontSize: vi.fn(),
  setByteStringBase: vi.fn(),
  setPageSize: vi.fn(),
  setKeepAwake: vi.fn(),
});

const renderPrefs = (search = "", prefs = {}) => {
  const router = createMemoryRouter([{ path: "/preferences", element: <Preferences /> }], {
    initialEntries: ["/preferences" + search],
  });
  return render(
    <UIPreferencesContext.Provider
      value={{
        theme: "light",
        fontSize: "fs-6",
        bytesStringBase2: false,
        pageSize: 25,
        keepAwake: "never",
        ...setters(),
        ...prefs,
      }}
    >
      <RouterProvider router={router} />
    </UIPreferencesContext.Provider>,
  );
};

describe("Preferences page", () => {
  beforeEach(() => {
    axios.get.mockReset().mockResolvedValue({ data: {} });
    axios.post.mockReset().mockResolvedValue({ data: {} });
    axios.put.mockReset().mockResolvedValue({ data: {} });
    axios.delete.mockReset().mockResolvedValue({ data: {} });
  });

  it("opens on Settings, stages changes, and applies them only on Save", () => {
    const p = setters();
    renderPrefs("", p);
    expect(screen.getByLabelText("Theme")).toHaveValue("light");
    expect(screen.getByTestId("button-save")).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Theme"), { target: { value: "dark" } });
    fireEvent.change(screen.getByLabelText("Text size"), { target: { value: "fs-5" } });
    fireEvent.change(screen.getByLabelText("Sizes are written in"), { target: { value: "true" } });
    fireEvent.change(screen.getByLabelText("Rows per table page"), { target: { value: "50" } });
    expect(p.setTheme).not.toHaveBeenCalled();
    expect(screen.getByTestId("button-save")).toBeEnabled();

    fireEvent.click(screen.getByTestId("button-save"));
    expect(p.setTheme).toHaveBeenCalledWith("dark");
    expect(p.setFontSize).toHaveBeenCalledWith("fs-5");
    expect(p.setByteStringBase).toHaveBeenCalledWith("true");
    expect(p.setPageSize).toHaveBeenCalledWith(50);
  });

  it("shows a theme from the old UI as light", () => {
    renderPrefs("", { theme: "ocean" });
    expect(screen.getByLabelText("Theme")).toHaveValue("light");
  });

  it("goes to the tab named in the address, switches tabs, and keeps an unsaved change live across them", () => {
    const p = setters();
    renderPrefs("", { ...p });
    expect(screen.getByLabelText("Keep the Mac awake during snapshots and checks")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Keep the Mac awake during snapshots and checks"), {
      target: { value: "ac" },
    });
    expect(p.setKeepAwake).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("tab-notifications"));
    expect(screen.queryByLabelText("Theme")).not.toBeInTheDocument();
    expect(screen.getByTestId("button-save")).toBeEnabled();

    fireEvent.click(screen.getByTestId("button-save"));
    expect(p.setKeepAwake).toHaveBeenCalledWith("ac");
  });

  const renderWithElsewhere = () => {
    const Elsewhere = () => <div data-testid="elsewhere">gone</div>;
    const Wrapper = () => (
      <div>
        <Link to="/elsewhere">Away</Link>
        <Preferences />
      </div>
    );
    const router = createMemoryRouter(
      [
        { path: "/preferences", element: <Wrapper /> },
        { path: "/elsewhere", element: <Elsewhere /> },
      ],
      { initialEntries: ["/preferences"] },
    );
    return render(
      <UIPreferencesContext.Provider
        value={{ theme: "light", fontSize: "fs-6", bytesStringBase2: false, pageSize: 25, keepAwake: "never", ...setters() }}
      >
        <RouterProvider router={router} />
      </UIPreferencesContext.Provider>,
    );
  };

  it("warns before leaving with unsaved changes, and leaves when confirmed", async () => {
    renderWithElsewhere();
    fireEvent.change(screen.getByLabelText("Theme"), { target: { value: "dark" } });

    fireEvent.click(screen.getByText("Away"));
    expect(screen.getByText("Leave without saving?")).toBeInTheDocument();
    expect(screen.queryByTestId("elsewhere")).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(screen.getByTestId("elsewhere")).toBeInTheDocument());
  });

  it("stays on the page when the warning is cancelled", async () => {
    renderWithElsewhere();
    fireEvent.change(screen.getByLabelText("Theme"), { target: { value: "dark" } });

    fireEvent.click(screen.getByText("Away"));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByText("Leave without saving?")).not.toBeInTheDocument());
    expect(screen.queryByTestId("elsewhere")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Theme")).toHaveValue("dark");
  });

});

describe("Notifications tab", () => {
  const dest = (over = {}) => ({
    id: "d1",
    type: "imessage",
    name: "iPhone",
    target: "+15550100",
    failures: ["health", "failed"],
    success: { freq: "off" },
    ...over,
  });

  const serve = (destinations = [dest()], smtp = {}) =>
    axios.get.mockImplementation((url) => {
      if (url.endsWith("/destinations")) {
        return Promise.resolve({ data: { repeatSeconds: 43200, smtp, destinations } });
      }
      if (url.includes("/log")) {
        return Promise.resolve({
          data: [
            { sentAt: "2026-10-23T10:00:00Z", destination: "d1", event: "failed", status: "sent" },
            {
              sentAt: "2026-10-23T09:00:00Z",
              destination: "d1",
              event: "test",
              status: "failed",
              error: "no Messages",
              attempts: 2,
            },
          ],
        });
      }
      return Promise.resolve({ data: {} });
    });

  beforeEach(() => {
    axios.get.mockReset();
    axios.put.mockReset().mockResolvedValue({ data: {} });
    axios.post.mockReset().mockResolvedValue({ data: {} });
  });

  it("shows each destination with what it hears about, and the recent messages", async () => {
    serve();
    renderPrefs("?tab=notifications");
    await waitFor(() =>
      expect(within(screen.getByTestId("notification-destinations")).getByText("iPhone")).toBeInTheDocument(),
    );

    expect(screen.getByLabelText("Send to for iPhone")).toHaveValue("+15550100");
    expect(screen.getByLabelText("Failures for iPhone")).toHaveTextContent("2 of 4 failures");
    await waitFor(() => expect(within(screen.getByTestId("recent-messages")).getByText("Sent")).toBeInTheDocument());
    expect(screen.getByText("no Messages")).toBeInTheDocument();
    expect(screen.getByText("2 tries")).toBeInTheDocument();
  });

  it("saves a change at once, and text only when the field is left", async () => {
    serve();
    renderPrefs("?tab=notifications");
    await waitFor(() => expect(screen.getByLabelText("Send to for iPhone")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Success messages for iPhone"), { target: { value: "now" } });
    await waitFor(() => expect(axios.put).toHaveBeenCalledTimes(1));
    expect(axios.put.mock.calls[0][1].destinations[0].success.freq).toBe("now");
    // shown in both the Destinations and Email server panel headers, so it's visible wherever you're looking
    await waitFor(() => expect(screen.getAllByText("Saved.")).toHaveLength(2));

    fireEvent.change(screen.getByLabelText("Send to for iPhone"), { target: { value: "+15550199" } });
    expect(axios.put).toHaveBeenCalledTimes(1);
    fireEvent.blur(screen.getByLabelText("Send to for iPhone"));
    await waitFor(() => expect(axios.put).toHaveBeenCalledTimes(2));
    expect(axios.put.mock.calls[1][1].destinations[0].target).toBe("+15550199");
    expect(axios.put.mock.calls[1][1].repeatSeconds).toBe(43200);
  });

  it("picks which failures to hear about", async () => {
    serve();
    renderPrefs("?tab=notifications");
    await waitFor(() => expect(screen.getByLabelText("Failures for iPhone")).toBeInTheDocument());
    fireEvent.click(screen.getByLabelText("Failures for iPhone"));
    fireEvent.click(screen.getByLabelText("Snapshot finished with skipped files"));
    await waitFor(() => expect(axios.put).toHaveBeenCalled());
    expect(axios.put.mock.calls[0][1].destinations[0].failures).toEqual(["health", "failed", "skipped"]);
  });

  it("adds a destination, tests one, and deletes one after confirming", async () => {
    serve();
    renderPrefs("?tab=notifications");
    await waitFor(() => expect(screen.getByText("Add destination")).toBeInTheDocument());

    fireEvent.click(screen.getByText("Add destination"));
    fireEvent.click(screen.getByText("This Mac"));
    await waitFor(() => expect(axios.put).toHaveBeenCalled());
    expect(axios.put.mock.calls[0][1].destinations).toHaveLength(2);

    fireEvent.click(screen.getByLabelText("Test iPhone"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/notifications/destinations/d1/test", {}));
    await waitFor(() => expect(screen.getAllByText("Test message sent to iPhone.")).toHaveLength(2));

    axios.put.mockClear();
    fireEvent.click(screen.getByLabelText("Delete iPhone"));
    expect(axios.put).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId("confirm"));
    await waitFor(() => expect(axios.put).toHaveBeenCalled());
    expect(axios.put.mock.calls[0][1].destinations.map((d) => d.id)).not.toContain("d1");
  });

  it("explains a failed save or test", async () => {
    serve();
    axios.put.mockRejectedValue({ message: "x", response: { data: { message: "disk full" } } });
    axios.post.mockRejectedValue({ message: "no Messages" });
    renderPrefs("?tab=notifications");
    await waitFor(() => expect(screen.getByLabelText("Success messages for iPhone")).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText("Success messages for iPhone"), { target: { value: "now" } });
    await waitFor(() => expect(screen.getAllByText("Not saved: disk full")).toHaveLength(2));
    fireEvent.click(screen.getByLabelText("Test iPhone"));
    await waitFor(() => expect(screen.getAllByText("Test to iPhone failed: no Messages")).toHaveLength(2));
  });

  it("saves a From override for an email destination on blur", async () => {
    serve([dest({ id: "e1", type: "email", name: "Email", target: "me@x.com" })]);
    renderPrefs("?tab=notifications");
    await waitFor(() => expect(screen.getByLabelText("Send from for Email")).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText("Send from for Email"), { target: { value: "alerts@work.example" } });
    expect(axios.put).not.toHaveBeenCalled();
    fireEvent.blur(screen.getByLabelText("Send from for Email"));
    await waitFor(() => expect(axios.put).toHaveBeenCalled());
    expect(axios.put.mock.calls[0][1].destinations[0].from).toBe("alerts@work.example");
  });

  it("shows and saves the SMTP server settings", async () => {
    serve([dest()], { server: "smtp.example.com", port: 587, from: "backups@example.com" });
    renderPrefs("?tab=notifications");
    await waitFor(() => expect(screen.getByLabelText("SMTP server")).toHaveValue("smtp.example.com"));
    expect(screen.getByLabelText("Port")).toHaveValue(587);
    expect(screen.getByLabelText("From address")).toHaveValue("backups@example.com");

    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "mark" } });
    fireEvent.blur(screen.getByLabelText("Username"));
    await waitFor(() => expect(axios.put).toHaveBeenCalled());
    expect(axios.put.mock.calls[0][1].smtp).toEqual({
      server: "smtp.example.com",
      port: 587,
      username: "mark",
      password: "",
      from: "backups@example.com",
    });
  });

  it("tests the email server on its own, independent of any destination", async () => {
    serve([]);
    renderPrefs("?tab=notifications");
    await waitFor(() => expect(screen.getByLabelText("Test the email server")).toBeDisabled());

    fireEvent.change(screen.getByLabelText("SMTP server"), { target: { value: "smtp.example.com" } });
    fireEvent.blur(screen.getByLabelText("SMTP server"));
    await waitFor(() => expect(screen.getByLabelText("Test the email server")).toBeEnabled());

    fireEvent.click(screen.getByLabelText("Test the email server"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/notifications/smtp-test", {}));
    await waitFor(() => expect(screen.getAllByText("Test message sent.")).toHaveLength(2));
  });

  it("says when there are no destinations", async () => {
    serve([]);
    renderPrefs("?tab=notifications");
    await waitFor(() => expect(screen.getByText(/No destinations/)).toBeInTheDocument());
  });

  it("counts failures for the picker label", () => {
    expect(failuresLabel({ failures: [] })).toBe("None");
    expect(failuresLabel(newDestination("mac"))).toBe("All failures");
  });
});

describe("HealthBanner", () => {
  const renderBanner = () =>
    render(
      <MemoryRouter>
        <HealthBanner />
      </MemoryRouter>,
    );

  it("shows one row per other failing check, with a check-specific action, and dismisses it", async () => {
    axios.get.mockReset().mockImplementation((url) =>
      Promise.resolve({
        data:
          url === "/api/v1/verify/status"
            ? {
                state: "failing",
                since: "2026-10-23T10:00:00Z",
                checks: [
                  {
                    name: "Snapshots are recent",
                    ok: false,
                    detail: "/Applications: newest snapshot is 16h old",
                    sources: [{ userName: "u", host: "h", path: "/Applications" }],
                  },
                ],
              }
            : { verifications: [], running: [] },
      }),
    );
    axios.post.mockReset().mockResolvedValue({ data: {} });

    const { unmount } = renderBanner();
    await waitFor(() =>
      expect(screen.getByTestId("verify-banner")).toHaveTextContent("/Applications: newest snapshot is 16h old"),
    );

    fireEvent.click(screen.getByText("Snapshot now"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith(expect.stringContaining("/api/v1/sources/upload?"), {}));

    fireEvent.click(screen.getByTitle("Dismiss until this changes"));
    await waitFor(() =>
      expect(axios.post).toHaveBeenCalledWith("/api/v1/verify/checks/dismiss", { names: ["Snapshots are recent"] }),
    );
    unmount();

    axios.get.mockResolvedValue({ data: { state: "ok", checks: [] } });
    renderBanner();
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByTestId("verify-banner")).not.toBeInTheDocument();
  });

  it("falls back to re-running the full check for a repo-wide check with no single source", async () => {
    axios.get.mockReset().mockImplementation((url) =>
      Promise.resolve({
        data:
          url === "/api/v1/verify/status"
            ? {
                state: "failing",
                since: "2026-10-23T10:00:00Z",
                checks: [{ name: "Snapshots can be read", ok: false, detail: "unable to list manifests" }],
              }
            : { verifications: [], running: [] },
      }),
    );
    axios.post.mockReset().mockResolvedValue({ data: {} });

    renderBanner();
    await waitFor(() => expect(screen.getByTestId("verify-banner")).toHaveTextContent("unable to list manifests"));

    fireEvent.click(screen.getByText("Run full check"));
    await waitFor(() => expect(axios.post).toHaveBeenCalledWith("/api/v1/verify/run", {}));
  });

  it("stays out of the way when the status cannot be read", async () => {
    axios.get.mockReset().mockRejectedValue(new Error("down"));
    renderBanner();
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByTestId("verify-banner")).not.toBeInTheDocument();
  });
});

describe("About page", () => {
  it("shows the versions and what this build adds", () => {
    const router = createMemoryRouter([{ path: "*", element: <About /> }]);
    render(
      <UIPreferencesContext.Provider value={{ pageSize: 25 }}>
        <RouterProvider router={router} />
      </UIPreferencesContext.Provider>,
    );
    expect(screen.getByTestId("about-ui-version")).toHaveTextContent("custom-test");
    expect(screen.getByText("Server version")).toBeInTheDocument();
    expect(screen.getByText(/Ignores: Exclude and Ignore-errors rules in one page/)).toBeInTheDocument();
  });
});
