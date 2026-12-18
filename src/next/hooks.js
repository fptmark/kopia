import { useCallback, useEffect, useRef, useState } from "react";
import { api, errorMessage } from "./api";

/** How often a page re-reads something that changes on its own. Use these, not a number. */
export const POLL = {
  /** a task being followed line by line */
  now: 500,
  /** work in progress: a running snapshot, the task list */
  live: 3000,
  /** state shown next to live work (verifications, source status) */
  brisk: 5000,
  /** a page the user is likely sitting on: repository status */
  steady: 10000,
  /** slow-moving figures */
  lazy: 30000,
  /** hardly ever changes */
  slow: 60000,
};

/**
 * Loads data and keeps it: { data, error, loading, reload }.
 *
 * load is a function returning a promise of the data (or a URL, which is fetched as JSON). It runs again when
 * deps change and, if refreshMs is set, on that interval without showing the loading state. A newer request
 * wins; an older answer that arrives late is dropped. until(data) stops the interval once the data says the
 * thing it follows is finished (a task that ended, a search that is no longer running).
 */
export function useLoad(load, deps = [], { refreshMs = 0, enabled = true, until } = {}) {
  const [state, setState] = useState({ data: undefined, error: null, loading: enabled });
  const latestRef = useRef(0);
  const loadRef = useRef(load);
  loadRef.current = load;
  const untilRef = useRef(until);
  untilRef.current = until;
  const finishedRef = useRef(false);

  const run = useCallback((quiet) => {
    const id = ++latestRef.current;
    if (!quiet) {
      setState((s) => ({ ...s, loading: true, error: null }));
    }
    const source = loadRef.current;
    const promise = typeof source === "string" ? api.get(source).then((r) => r.data) : source();
    promise.then(
      (data) => {
        if (id === latestRef.current) {
          finishedRef.current = !!untilRef.current?.(data);
          setState({ data, error: null, loading: false });
        }
      },
      (e) => id === latestRef.current && setState((s) => ({ data: s.data, error: errorMessage(e), loading: false })),
    );
  }, []);

  useEffect(() => {
    if (!enabled) {
      return undefined;
    }
    finishedRef.current = false;
    run(false);
    if (!refreshMs) {
      return undefined;
    }
    const t = window.setInterval(() => !finishedRef.current && run(true), refreshMs);
    return () => window.clearInterval(t);
    // deps is the caller's list of what the request depends on
    // eslint-disable-next-line @eslint-react/exhaustive-deps
  }, [enabled, refreshMs, run, ...deps]);

  const reload = useCallback(() => run(false), [run]);
  const refresh = useCallback(() => run(true), [run]);

  return { ...state, reload, refresh };
}

/** A value that follows another one after it has stopped changing for ms. */
export function useDebounced(value, ms = 250) {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = window.setTimeout(() => setV(value), ms);
    return () => window.clearTimeout(t);
  }, [value, ms]);
  return v;
}

/** The query string of the page as an object, and a function that changes it without adding history entries. */
export function queryState(location, navigate) {
  const q = Object.fromEntries(new URLSearchParams(location.search));
  const set = (changes) => {
    const next = new URLSearchParams(location.search);
    for (const [k, v] of Object.entries(changes)) {
      if (v === undefined || v === null || v === "") {
        next.delete(k);
      } else {
        next.set(k, v);
      }
    }
    navigate({ search: next.toString() }, { replace: true });
  };
  return [q, set];
}

/**
 * The one message a page or panel shows about what the user just did: { message, success, error, clear }.
 * message is {kind, text} or null. Show it with <NoticeBar notice={notice} />.
 */
export function useNotice() {
  const [message, setMessage] = useState(null);
  return {
    message,
    show: useCallback((kind, text) => setMessage({ kind, text }), []),
    success: useCallback((text) => setMessage({ kind: "success", text }), []),
    error: useCallback((text) => setMessage({ kind: "error", text }), []),
    clear: useCallback(() => setMessage(null), []),
  };
}

/**
 * Runs an async user action with its busy flag, and reports the outcome to a notice:
 *   const act = useAction(notice);
 *   act.run(() => removeRepo(id), { ok: "Removed.", fail: "Not removed", then: reload });
 * ok is the success text, or a function of the result returning text or {kind, text} (nothing is shown when
 * it returns empty), fail the
 * prefix of the failure text ("Not removed: reason"; "" shows the bare reason), then runs after success. run resolves to true on
 * success and false on failure, so callers can chain; busy is true while it runs.
 */
export function useAction(notice) {
  const [busy, setBusy] = useState(false);
  const noticeRef = useRef(notice);
  noticeRef.current = notice;
  const run = useCallback((action, { ok, fail = "Failed", then } = {}) => {
    setBusy(true);
    // started right away (the caller may rely on that, e.g. a navigation guard), but a synchronous throw
    // is still reported as a failure
    let started;
    try {
      started = Promise.resolve(action());
    } catch (e) {
      started = Promise.reject(e);
    }
    return started
      .then(
        (result) => {
          const out = typeof ok === "function" ? ok(result) : ok;
          if (out) {
            // a string is a success; {kind, text} shows that kind (e.g. a warning)
            if (typeof out === "object") {
              noticeRef.current?.show(out.kind, out.text);
            } else {
              noticeRef.current?.success(out);
            }
          }
          then?.(result);
          return true;
        },
        (e) => {
          noticeRef.current?.error(fail ? fail + ": " + errorMessage(e) : errorMessage(e));
          return false;
        },
      )
      .finally(() => setBusy(false));
  }, []);
  return { busy, run };
}
