import React, { useCallback, useEffect, useMemo, useState } from "react";
import Button from "react-bootstrap/Button";
import { useBlocker, useLocation, useNavigationType } from "react-router";
import { useAction, useNotice } from "../hooks";
import { Breadcrumbs } from "./Breadcrumbs";
import { ConfirmDialog } from "./ConfirmDialog";
import { NoticeBar } from "./Feedback";
import { PagerSlotContext } from "./PagerSlot";
import { pageKey, trailAfter, trailStore, useTrail } from "../trail";

/**
 * The frame every page uses: breadcrumbs, optional title with a line under it, and actions on the right.
 *
 * The breadcrumb trail builds itself (trail.js): each page adds itself when it opens, a top tab starts a new
 * trail, and going back or clicking a crumb cuts it back to that page. A page only says what it is called
 * (crumb, else its title) and, for when it is opened with no history (a reload, a bookmark), its default
 * parents: trail is [{label, to?}] from the top down, an item without `to` being the page itself.
 *
 * Passing onSave turns on the page's save handling: a Save button appears in the actions row (enabled only
 * while dirty), saving and its errors are tracked here instead of per page, and navigating away (in app, or
 * closing/reloading the tab) while dirty asks for confirmation first. onDiscard, if given, runs when the user
 * confirms leaving without saving (to drop a local draft). saveDisabledReason explains a disabled Save button
 * (e.g. "Pick a source below first") when dirty alone would not say why.
 */
export function Page({
  title,
  subtitle,
  trail,
  crumb,
  actions,
  children,
  dirty = false,
  onSave,
  onDiscard,
  saveLabel = "Save",
  savingLabel = "Saving…",
  saveDisabledReason,
}) {
  const [slot, setSlot] = useState(null);
  const pager = useMemo(() => ({ slot, setSlot }), [slot]);
  const location = useLocation();
  const hasSave = typeof onSave === "function";

  const notice = useNotice();
  const { busy: saving, run } = useAction(notice);
  // saving suppresses the blocker too: a page's own onSave often navigates away on success, and that
  // navigation should not trip the very guard the save was supposed to satisfy. Only a change of pathname
  // counts as leaving -- a tab switch or filter that only changes the query string stays on the same page,
  // and the draft (and dirty state) survives that on its own.
  const blocker = useBlocker(
    useCallback(
      ({ currentLocation, nextLocation }) =>
        hasSave && dirty && !saving && currentLocation.pathname !== nextLocation.pathname,
      [hasSave, dirty, saving],
    ),
  );

  useEffect(() => {
    if (!hasSave || !dirty) {
      return undefined;
    }
    const onBeforeUnload = (e) => {
      e.preventDefault();
      e.returnValue = "";
    };
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => window.removeEventListener("beforeunload", onBeforeUnload);
  }, [hasSave, dirty]);

  // onSave may validate synchronously and throw (rather than return a rejected promise), e.g. a policy that
  // fails cleanPolicy()'s checks; run catches that too, so it lands in the notice below.
  const save = () => {
    notice.clear();
    run(() => onSave(), { fail: "Not saved" });
  };

  const own = trail ?? [];
  const last = own[own.length - 1];
  const name = crumb ?? (last && !last.to ? last.label : undefined) ?? (typeof title === "string" ? title : undefined);
  const navType = useNavigationType();
  const history = useTrail();
  const here = location.pathname + location.search;
  // the page's own state (a folder's snapshot, say) goes with its crumb, so coming back to it finds it as it was
  const kept = JSON.stringify(location.state ? { ...location.state, items: undefined } : null);
  const entry = useMemo(
    () => (name ? { key: pageKey(here), to: here, label: name, state: JSON.parse(kept) ?? undefined } : null),
    [name, here, kept],
  );
  const parents = JSON.stringify(own.filter((c) => c.to).map((c) => [c.label, c.to, c.state]));
  const fallback = useMemo(() => JSON.parse(parents).map(([label, to, state]) => ({ label, to, state })), [parents]);
  // what is shown is worked out here, so the first paint is already right; the effect then stores it
  const crumbs = entry ? trailAfter(history, entry, navType, fallback) : [];
  useEffect(() => {
    if (entry) {
      trailStore.open(entry, navType, fallback);
    }
    // not on a change of the trail itself: a top tab clears it while this page is still on its way out
  }, [entry, navType, fallback]);
  // a trail of only this page would repeat the title above it
  const shown = (crumbs.length < 2 ? [] : crumbs).map((c, i) =>
    i === crumbs.length - 1 ? { label: c.label } : { label: c.label, to: c.to, state: c.state },
  );

  return (
    <PagerSlotContext value={pager}>
      <div className="nx-page" data-testid="page">
        <Breadcrumbs trail={shown} />
        {(title || actions || hasSave) && (
          <div className="nx-page-header">
            <div>
              {title && <h1 className="nx-page-title">{title}</h1>}
              {subtitle && <div className="nx-page-subtitle">{subtitle}</div>}
            </div>
            {(actions || hasSave) && (
              <div className="nx-page-actions">
                {actions}
                {hasSave && (
                  <Button
                    variant="primary"
                    disabled={!dirty || saving}
                    onClick={save}
                    data-testid="button-save"
                    title={!dirty ? saveDisabledReason : undefined}
                  >
                    {saving ? savingLabel : saveLabel}
                  </Button>
                )}
              </div>
            )}
          </div>
        )}
        <NoticeBar notice={notice} />
        {children}
        <ConfirmDialog
          show={blocker.state === "blocked"}
          title="Leave without saving?"
          confirmLabel="Leave without saving"
          danger
          onCancel={() => blocker.reset()}
          onConfirm={() => {
            onDiscard?.();
            blocker.proceed();
          }}
        >
          This page has changes that have not been saved.
        </ConfirmDialog>
      </div>
    </PagerSlotContext>
  );
}
