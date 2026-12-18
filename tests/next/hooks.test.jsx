import { renderHook, act } from "@testing-library/react";
import { describe, it, expect, vi } from "vitest";
import { useAction, useLoad, useNotice } from "../../src/next/hooks";

function setup() {
  return renderHook(() => {
    const notice = useNotice();
    return { notice, action: useAction(notice) };
  });
}

describe("useAction", () => {
  it("reports success, runs what follows, and is busy meanwhile", async () => {
    const { result } = setup();
    const then = vi.fn();
    let release;
    let done;
    act(() => {
      done = result.current.action.run(() => new Promise((r) => (release = r)), { ok: (v) => `Got ${v}.`, then });
    });
    expect(result.current.action.busy).toBe(true);
    await act(async () => {
      release(7);
      await done;
    });
    expect(result.current.action.busy).toBe(false);
    expect(result.current.notice.message).toEqual({ kind: "success", text: "Got 7." });
    expect(then).toHaveBeenCalledWith(7);
  });

  it("reports a failure as 'prefix: reason' and resolves false without running what follows", async () => {
    const { result } = setup();
    const then = vi.fn();
    let ok;
    await act(async () => {
      ok = await result.current.action.run(() => Promise.reject(new Error("disk full")), { fail: "Not saved", then });
    });
    expect(ok).toBe(false);
    expect(then).not.toHaveBeenCalled();
    expect(result.current.notice.message.kind).toBe("error");
    expect(result.current.notice.message.text).toMatch(/^Not saved: /);
  });

  it("shows nothing for a success with no text, and a notice can be cleared", async () => {
    const { result } = setup();
    await act(async () => {
      await result.current.action.run(() => Promise.resolve(), {});
    });
    expect(result.current.notice.message).toBeNull();
    act(() => result.current.notice.error("x"));
    act(() => result.current.notice.clear());
    expect(result.current.notice.message).toBeNull();
  });
});

describe("useLoad until", () => {
  it("keeps polling until the data says it is finished, then stops", async () => {
    vi.useFakeTimers();
    try {
      let n = 0;
      const load = vi.fn(() => Promise.resolve({ n: ++n }));
      const { result } = renderHook(() => useLoad(load, [], { refreshMs: 100, until: (d) => d.n >= 3 }));
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1000);
      });
      expect(result.current.data.n).toBe(3);
      expect(load).toHaveBeenCalledTimes(3);
    } finally {
      vi.useRealTimers();
    }
  });
});
