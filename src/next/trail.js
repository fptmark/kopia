// The breadcrumb trail: where you are, built from where you have been. Every page adds itself when it opens;
// a top tab starts a new trail; going back (or clicking a crumb) cuts it back to that page. A page opened with
// no history (a reload, a bookmark) starts from the default parents it declares itself.
import { useSyncExternalStore } from "react";

const KEY = "nextTrail";

const load = () => {
  try {
    const v = JSON.parse(window.sessionStorage.getItem(KEY) ?? "[]");
    return Array.isArray(v) ? v : [];
  } catch {
    return [];
  }
};

let stack = typeof window === "undefined" ? [] : load();
const subscribers = new Set();

const same = (a, b) =>
  a.length === b.length &&
  a.every(
    (e, i) =>
      e.key === b[i].key &&
      e.to === b[i].to &&
      e.label === b[i].label &&
      JSON.stringify(e.state) === JSON.stringify(b[i].state),
  );

function set(next) {
  if (same(stack, next)) {
    return;
  }
  stack = next;
  try {
    window.sessionStorage.setItem(KEY, JSON.stringify(next));
  } catch {
    // a full or blocked store only costs the trail surviving a reload
  }
  subscribers.forEach((f) => f());
}

/**
 * The trail after opening a page. entry is {key, to, label, state}; fallback is the page's own default parents
 * ([{label, to, state}]), used only when there is no history to build on. A page already in the trail cuts it back to
 * that page, so going back or clicking a crumb shortens it and nothing is ever listed twice.
 */
export function trailAfter(current, entry, navType, fallback = []) {
  const defaults = fallback.map((f) => ({ key: pageKey(f.to), to: f.to, label: f.label, state: f.state, auto: true }));
  const at = current.findIndex((e) => e.key === entry.key);
  if (at >= 0) {
    const before = current.slice(0, at);
    // parents the page only guessed (it was opened with no history) follow what it now knows of its parents
    return [...(before.every((e) => e.auto) ? defaults : before), entry];
  }
  if (current.length === 0 || navType === "POP") {
    return [...defaults, entry];
  }
  return [...current, entry];
}

/** What identifies a page: its path and query, except the section, tab or view shown on it (on Snapshots, also
 * what a link into Browse has chosen). */
export function pageKey(to) {
  const [path, query = ""] = to.split("?");
  const q = new URLSearchParams(query);
  q.delete("section");
  q.delete("tab");
  q.delete("view");
  if (path === "/snapshots") {
    // a link into Browse (source, target, snapshot) chooses what the tab shows; it is still the same page
    q.delete("source");
    q.delete("repo");
    q.delete("snapshot");
  }
  q.sort();
  const rest = q.toString();
  return rest ? path + "?" + rest : path;
}

export const trailStore = {
  get: () => stack,
  subscribe: (f) => {
    subscribers.add(f);
    return () => subscribers.delete(f);
  },
  /** A top tab: the trail starts again from the page it opens. */
  reset: () => set([]),
  open: (entry, navType, fallback) => set(trailAfter(stack, entry, navType, fallback)),
};

export const useTrail = () => useSyncExternalStore(trailStore.subscribe, trailStore.get);
