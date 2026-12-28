import { useCallback, useEffect, useMemo, useState } from "react";
import { api, errorMessage } from "../api";
import { useDebounced } from "../hooks";
import { repoAlgorithms } from "../repos";
import { repoPath } from "../repository";
import { sourceQueryStringParams } from "../snapshots";
import { cleanPolicy, setPath } from "./helpers";

const url = (target, repoID) => repoPath(repoID, "/api/v1/policy") + "?" + sourceQueryStringParams(target);

/**
 * Loads the policy of a target ({host, userName, path}), keeps the edits, asks the server what is in effect
 * for them, and saves or deletes. repoID scopes every call to one repo -- which repo a multi-repo source's
 * policy belongs to is otherwise ambiguous. Returns {policy, loaded, error, isNew, change, resolved,
 * algorithms, valid, save, remove, saved, dirty, reload}. reload reads the stored policy again (what a template
 * change wrote), dropping unsaved edits. valid() returns the policy to save or throws an Error saying
 * what is wrong.
 */
export function usePolicy(target, { enabled = true, repoID } = {}) {
  const [policy, setPolicy] = useState(null);
  const [original, setOriginal] = useState("");
  const [isNew, setIsNew] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState("");
  const [resolved, setResolved] = useState(null);
  const [algorithms, setAlgorithms] = useState(null);
  const key = sourceQueryStringParams(target);

  useEffect(() => {
    // a new target starts from nothing, so the old one's settings are never shown or saved for it
    setPolicy(null);
    setResolved(null);
    setError("");
    setSaved(false);
    if (!enabled) {
      return undefined;
    }
    let live = true;
    repoAlgorithms()
      .then((data) => live && setAlgorithms(data))
      .catch(() => {});
    api
      .get(url(target, repoID))
      .then((r) => {
        if (live) {
          setPolicy(r.data || {});
          setOriginal(JSON.stringify(cleanPolicy(r.data || {})));
          setIsNew(false);
        }
      })
      .catch((e) => {
        if (!live) {
          return;
        }
        if (e.response?.data?.code === "NOT_FOUND" || e.response?.status === 404) {
          setPolicy({});
          setOriginal("{}");
          setIsNew(true);
        } else {
          setError(errorMessage(e));
        }
      });
    return () => {
      live = false;
    };
    // the target is its query string
    // eslint-disable-next-line @eslint-react/exhaustive-deps
  }, [key, enabled, repoID]);

  const draft = useMemo(() => {
    try {
      return JSON.stringify(cleanPolicy(policy));
    } catch {
      return null; // a time of day that is still being typed
    }
  }, [policy]);
  const settled = useDebounced(draft, 300);

  useEffect(() => {
    if (settled === null || policy === null) {
      return undefined;
    }
    let live = true;
    api
      .post(repoPath(repoID, "/api/v1/policy/resolve") + "?" + key, {
        updates: JSON.parse(settled),
        numUpcomingSnapshotTimes: 5,
      })
      .then((r) => live && setResolved(r.data))
      .catch(() => {});
    return () => {
      live = false;
    };
    // the policy itself is what settled is made from
    // eslint-disable-next-line @eslint-react/exhaustive-deps
  }, [settled, key, repoID]);

  const change = useCallback((path, value) => setPolicy((p) => setPath(p, path, value)), []);
  const valid = useCallback(() => cleanPolicy(policy), [policy]);
  const save = useCallback(() => {
    const sent = cleanPolicy(policy);
    return api.put(url(target, repoID), sent).then((r) => {
      // what was just stored is the new baseline, so leaving the page no longer counts as losing changes
      setOriginal(JSON.stringify(sent));
      setSaved(true);
      return r;
    });
  }, [policy, target, repoID]);
  const remove = useCallback(() => api.delete(url(target, repoID)), [target, repoID]);

  // reads what is stored again without the page going back to "loading" (so the tab stays where it is)
  const reload = useCallback(
    () =>
      api
        .get(url(target, repoID))
        .then((r) => {
          setPolicy(r.data || {});
          setOriginal(JSON.stringify(cleanPolicy(r.data || {})));
          setIsNew(false);
        })
        .catch(() => {}),
    [target, repoID],
  );

  return {
    policy,
    loaded: policy !== null,
    error,
    isNew,
    change,
    resolved,
    algorithms,
    valid,
    save,
    remove,
    saved,
    reload,
    // a setting that cannot be read yet (a time still being typed) counts as a change, so Save can say what is wrong
    dirty: draft === null || draft !== original,
  };
}
