import { describe, it, expect } from "vitest";
import { scheduleText } from "../../../src/next/policy/scheduleState";

describe("scheduleText", () => {
  it("says snap and how often", () => {
    expect(scheduleText({ intervalSeconds: 14400 })).toBe("snap every 4 hr");
    expect(scheduleText({ intervalSeconds: 5400 })).toBe("snap every 90 min");
    expect(scheduleText({ intervalSeconds: 86400 })).toBe("snap every 1 day");
  });

  it("names times of day and cron, and several kinds together", () => {
    expect(
      scheduleText({
        timeOfDay: [
          { hour: 9, min: 30 },
          { hour: 21, min: 5 },
        ],
      }),
    ).toBe("snap at 9:30, 21:05");
    expect(scheduleText({ cron: ["0 2 * * *"] })).toBe("snap by cron");
    expect(scheduleText({ intervalSeconds: 3600, timeOfDay: [{ hour: 2, min: 0 }] })).toBe("snap every 1 hr, at 2:00");
  });

  it("is empty when nothing runs on its own", () => {
    expect(scheduleText({ runMissed: true })).toBe("");
    expect(scheduleText({ manual: true })).toBe("");
    expect(scheduleText(undefined)).toBe("");
  });
});
