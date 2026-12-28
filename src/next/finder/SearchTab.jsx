import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Button from "react-bootstrap/Button";
import ProgressBar from "react-bootstrap/ProgressBar";
import { formatCount, formatDate, formatDateTime, formatDay } from "../format";
import {
  allScopeKeys,
  availableRanges,
  cancelSearch,
  dateInputValue,
  hitLinks,
  resultRows,
  scopeKey,
  searchPlan,
  searchRange,
  searchScopes,
  selectedRange,
  startSearch,
  useSearches,
} from "../search";
import { useAction, useNotice } from "../hooks";
import { loadRulesStatus } from "../rules";
import { sourcePathFromString } from "../snapshots";
import {
  Busy,
  Check,
  Chip,
  DataTable,
  DateTimeText,
  EmptyState,
  Field,
  FromLink,
  HandlingBadge,
  MiddleText,
  Muted,
  Notice,
  NoticeBar,
  Panel,
  PathText,
  Select,
  SizeText,
  SourceChip,
  TextInput,
  ToggleChip,
} from "../ui";

/** status for every result row, batched one call per source since the status endpoint takes one at a time;
 * keyed by "source|path" since the same absolute path could in principle recur under a different source. */
function useRulesStatus(rows) {
  const [status, setStatus] = useState({});
  const [reloadAt, setReloadAt] = useState(0);

  useEffect(() => {
    // a row's source is written as "user@host:/path" (how search results report it); the rules-status endpoint,
    // like Exclude/Ignore everywhere else, takes the bare path.
    const bySource = new Map();
    for (const r of rows) {
      const source = sourcePathFromString(r.source);
      if (!bySource.has(source)) {
        bySource.set(source, []);
      }
      bySource.get(source).push({ path: r.path, isDir: r.isDir });
    }

    let canceled = false;
    Promise.all(
      [...bySource.entries()].map(([source, items]) =>
        loadRulesStatus(source, items).then((byPath) => ({ source, byPath })),
      ),
    ).then((groups) => {
      if (canceled) {
        return;
      }
      const merged = {};
      for (const { source, byPath } of groups) {
        for (const [path, st] of Object.entries(byPath)) {
          merged[source + "|" + path] = st;
        }
      }
      setStatus(merged);
    });

    return () => {
      canceled = true;
    };
  }, [rows, reloadAt]);

  return { status, reload: () => setReloadAt((n) => n + 1) };
}

const SEARCHES_KEY = "nextSearches";
const SEARCH_FORM_KEY = "nextSearchForm";

function savedForm() {
  try {
    return JSON.parse(sessionStorage.getItem(SEARCH_FORM_KEY)) || {};
  } catch {
    return {};
  }
}

function remember(key, value) {
  try {
    if (value === null) {
      sessionStorage.removeItem(key);
    } else {
      sessionStorage.setItem(key, typeof value === "string" ? value : JSON.stringify(value));
    }
  } catch {
    /* the page works without it */
  }
}

function savedSearches() {
  try {
    const list = JSON.parse(sessionStorage.getItem(SEARCHES_KEY));
    return Array.isArray(list) ? list : [];
  } catch {
    return [];
  }
}

/** How many results are drawn at first; more are one click away, so a search with thousands stays quick. */
const FIRST_ROWS = 100;

/** A source's checkbox: all of its targets selected, none, or (indeterminate) some. */
function SourceCheck({ checked, some, onChange, label }) {
  const ref = useRef(null);
  useEffect(() => {
    if (ref.current) {
      ref.current.indeterminate = some && !checked;
    }
  }, [some, checked]);
  return (
    <input
      ref={ref}
      type="checkbox"
      className="form-check-input"
      aria-label={label}
      checked={checked}
      onChange={() => onChange()}
    />
  );
}

/** Which source/target pairs to search: a line per source, with a chip for each target that holds it. */
function Scopes({ scopes, selected, onToggle, onToggleSource, onAll, onNone, total }) {
  if (scopes.length === 0) {
    return <EmptyState>There are no snapshots to search yet.</EmptyState>;
  }
  return (
    <Panel
      title="Where to search"
      note={selected.size + " of " + total + " selected"}
      actions={
        <span className="nx-inline">
          <Button variant="link" size="sm" onClick={onAll} data-testid="select-all">
            Select all
          </Button>
          <Button variant="link" size="sm" onClick={onNone} data-testid="select-none">
            None
          </Button>
        </span>
      }
      data-testid="search-scopes"
    >
      {scopes.map((s) => {
        const on = s.targets.filter((t) => selected.has(scopeKey(s.source, t.repoId)));
        return (
          <div className="nx-scope" key={s.source} data-testid="scope-row">
            <label className="nx-scope-source nx-inline">
              <SourceCheck
                checked={on.length === s.targets.length}
                some={on.length > 0}
                onChange={() => onToggleSource(s)}
                label={"Search " + s.path}
              />
              <PathText>{s.path}</PathText>
            </label>
            <span className="nx-scope-targets">
              {s.targets.map((t) => (
                <ToggleChip
                  key={t.repoId}
                  selected={selected.has(scopeKey(s.source, t.repoId))}
                  onToggle={() => onToggle(s, t)}
                  title={
                    t.name +
                    ": " +
                    formatCount(t.count) +
                    (t.count === 1 ? " snapshot" : " snapshots") +
                    ", " +
                    formatDate(t.first) +
                    " to " +
                    formatDate(t.last)
                  }
                  data-testid="scope-chip"
                >
                  {t.name} {formatDay(t.first)} - {formatDay(t.last)}
                </ToggleChip>
              ))}
            </span>
          </div>
        );
      })}
    </Panel>
  );
}

/** Finds files by name in the chosen snapshots. targets is the load of loadScopeTargets, shared with Browse and Mount. */
export function SearchTab({ targets }) {
  const saved = useRef(savedForm()).current;
  const [pattern, setPattern] = useState(saved.pattern || "");
  const [range, setRange] = useState(saved.range || "30");
  const [from, setFrom] = useState(saved.from || "");
  const [to, setTo] = useState(saved.to || "");
  const [includeDirs, setIncludeDirs] = useState(!!saved.includeDirs);
  // what is switched off, not what is on, so a source or target that appears later is searched by default
  const [off, setOff] = useState(() => new Set(saved.off || []));
  const [searches, setSearches] = useState(savedSearches);
  const [toggled, setToggled] = useState(() => new Set());
  const [shown, setShown] = useState(FIRST_ROWS);
  const notice = useNotice();
  const { busy: starting, run } = useAction(notice);

  const scopes = useMemo(() => searchScopes(targets.data ?? []), [targets.data]);
  const allKeys = useMemo(() => allScopeKeys(scopes), [scopes]);
  const selected = useMemo(() => new Set(allKeys.filter((k) => !off.has(k))), [allKeys, off]);
  const repoNames = useMemo(
    () => Object.fromEntries((targets.data ?? []).map((t) => [t.repoId, t.name])),
    [targets.data],
  );

  useEffect(
    () => remember(SEARCH_FORM_KEY, { pattern, range, from, to, includeDirs, off: [...off] }),
    [pattern, range, from, to, includeDirs, off],
  );

  const forget = useCallback(() => {
    remember(SEARCHES_KEY, null);
    setSearches([]);
    setToggled(new Set());
    setShown(FIRST_ROWS);
  }, []);

  // follows the searches while they run; ones the server no longer knows (it was restarted) are dropped
  const followed = useSearches(searches);
  const statuses = followed.list;
  useEffect(() => {
    if (searches.length && followed.error) {
      forget();
    }
  }, [searches.length, followed.error, forget]);

  const running = !!statuses?.some((s) => s.running);
  const sum = (f) => (statuses ?? []).reduce((n, s) => n + (f(s) || 0), 0);
  const p = statuses && {
    snapshotsDone: sum((s) => s.progress?.snapshotsDone),
    snapshotsTotal: sum((s) => s.progress?.snapshotsTotal),
    directories: sum((s) => s.progress?.directories),
  };

  // what was found, minus what the chips have been switched off for since
  const rows = useMemo(() => {
    const all = statuses ? resultRows(statuses.map((s) => ({ repoId: s.repoId, results: s.results }))) : [];
    return all
      .map((r) => ({ ...r, hits: r.hits.filter((h) => !off.has(scopeKey(h.source, h.repoId))) }))
      .filter((r) => r.hits.length > 0);
  }, [statuses, off]);
  const rulesStatus = useRulesStatus(rows);

  const ranges = availableRanges(selectedRange(scopes, selected));
  const rangeValue = ranges.some((r) => r.value === range) ? range : "all";
  const dateLimits = allKeys.length
    ? (() => {
        const r = selectedRange(scopes, selected);
        return r.count ? { min: dateInputValue(r.first), max: dateInputValue(r.last) } : {};
      })()
    : {};

  const flip = (keys, on) =>
    setOff((o) => {
      const next = new Set(o);
      keys.forEach((k) => (on ? next.delete(k) : next.add(k)));
      return next;
    });
  const toggle = (s, t) => flip([scopeKey(s.source, t.repoId)], !selected.has(scopeKey(s.source, t.repoId)));
  const toggleSource = (s) => {
    const keys = s.targets.map((t) => scopeKey(s.source, t.repoId));
    flip(keys, !keys.every((k) => selected.has(k)));
  };

  const start = (e) => {
    e.preventDefault();
    const plan = searchPlan(scopes, selected);
    if (!pattern.trim() || plan.length === 0) {
      return;
    }
    notice.clear();
    const body = { pattern, includeDirs, ...searchRange(rangeValue, from, to) };
    run(
      () =>
        Promise.all(
          plan.map((x) =>
            startSearch({ ...body, sourcePaths: x.sourcePaths }, x.repoId).then((r) => ({
              repoId: x.repoId,
              id: r.id,
            })),
          ),
        ),
      {
        fail: "Unable to start the search",
        then: (list) => {
          remember(SEARCHES_KEY, list);
          setToggled(new Set());
          setShown(FIRST_ROWS);
          setSearches(list);
        },
      },
    );
  };

  const stop = () => Promise.all(searches.map((s) => cancelSearch(s.id).catch(() => {}))).then(followed.refresh);
  const clear = () => {
    searches.forEach((s) => cancelSearch(s.id).catch(() => {}));
    forget();
  };

  // one result opens by itself, since there is nothing else to look at
  const autoOpen = rows.length === 1;
  const isOpen = (key) => autoOpen !== toggled.has(key);
  const flip1 = (key) =>
    setToggled((t) => {
      const next = new Set(t);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });

  const items = [];
  for (const row of rows.slice(0, shown)) {
    if (row.hits.length === 1) {
      items.push({ id: row.key, kind: "single", row, hit: row.hits[0] });
    } else {
      items.push({ id: row.key, kind: "parent", row });
      if (isOpen(row.key)) {
        row.hits.forEach((hit, i) => items.push({ id: row.key + "#" + i, kind: "child", row, hit }));
      }
    }
  }

  const targetChip = (repoId) => <Chip key={repoId}>{repoNames[repoId] ?? repoId}</Chip>;

  const columns = [
    {
      id: "name",
      header: "Name",
      className: "nx-elastic",
      cell: (it) => {
        if (it.kind === "child") {
          return <span className="nx-hit-name nx-muted">{"↳"}</span>;
        }
        const { row } = it;
        const source = sourcePathFromString(row.source);
        return (
          <span className="nx-hit-name" data-testid="result-path">
            <span className="nx-hit-twisty" aria-hidden="true">
              {it.kind === "parent" ? (isOpen(row.key) ? "▾" : "▸") : ""}
            </span>
            <span className="nx-hit-text">
              <MiddleText className="nx-path" text={row.isDir ? row.name + "/" : row.name} />
              <div className="nx-muted small nx-hit-sub">
                <MiddleText className="nx-path" text={row.dir} tail={32} />
                <HandlingBadge
                  source={source}
                  path={row.path}
                  isDir={row.isDir}
                  status={rulesStatus.status[source + "|" + row.path]}
                  onChange={rulesStatus.reload}
                />
              </div>
            </span>
          </span>
        );
      },
    },
    {
      id: "size",
      header: "Size",
      align: "end",
      cell: (it) => (it.kind === "child" || it.row.isDir ? "" : <SizeText bytes={it.row.size} />),
    },
    {
      id: "modified",
      header: "Modified",
      cell: (it) =>
        it.kind === "child" ? (
          ""
        ) : (
          <span className="nx-num" title={formatDateTime(it.row.modTime)}>
            {formatDate(it.row.modTime)}
          </span>
        ),
    },
    {
      id: "snapshot",
      header: "Snapshot",
      cell: (it) =>
        it.kind === "parent" ? (
          <span data-testid="hit-count">{formatCount(it.row.hits.length)} snapshots</span>
        ) : (
          <DateTimeText value={it.hit.startTime} />
        ),
    },
    {
      id: "source",
      header: "Source",
      cell: (it) => <SourceChip source={{ path: sourcePathFromString(it.row.source) }} />,
    },
    {
      id: "target",
      header: "Target",
      cell: (it) => {
        if (it.kind !== "parent") {
          return targetChip(it.hit.repoId);
        }
        const ids = [...new Set(it.row.hits.map((h) => h.repoId))];
        return ids.length === 1 ? targetChip(ids[0]) : <Chip>{ids.length} targets</Chip>;
      },
    },
    {
      id: "actions",
      header: "",
      align: "end",
      interactive: true,
      cell: (it) => {
        if (it.kind === "parent") {
          return "";
        }
        const l = hitLinks(it.row, it.hit);
        const state = { label: it.row.name };
        // what each button acts on: the snapshot the hit was found in, or the hit itself (a file or a folder)
        const what = it.row.isDir ? "dir" : "file";
        const where = repoNames[it.hit.repoId] ?? it.hit.repoId;
        return (
          <span className="nx-hit-actions">
            {l.snapshot && (
              <Button
                as={FromLink}
                size="sm"
                variant="secondary"
                className="nx-hit-snap"
                to={l.snapshot}
                title={"Browse the snapshot of " + formatDateTime(it.hit.startTime) + " on " + where}
                data-testid="browse-snapshot"
              >
                Browse snap
              </Button>
            )}
            {l.browse ? (
              <Button
                as={FromLink}
                size="sm"
                variant="secondary"
                to={l.browse}
                state={state}
                title={"View " + what}
                data-testid="view-result"
              >
                View
              </Button>
            ) : (
              <Button
                size="sm"
                variant="secondary"
                href={l.view}
                target="_blank"
                rel="noreferrer"
                title={"View " + what}
                data-testid="view-result"
              >
                View
              </Button>
            )}
            <Button
              as={FromLink}
              size="sm"
              variant="primary"
              to={l.restore}
              state={state}
              title={"Restore " + what}
              data-testid="restore-result"
            >
              Restore
            </Button>
          </span>
        );
      },
    },
  ];

  return (
    <div className="nx-stack">
      <form onSubmit={start} data-testid="search-form" className="nx-row-stack">
        <Panel title="Find files">
          <Field label="File or folder name">
            {(id) => (
              <TextInput
                id={id}
                data-testid="search-pattern"
                placeholder="x.txt   *.xls   report*   Documents/*.docx"
                value={pattern}
                onChange={(v) => setPattern(v)}
              />
            )}
          </Field>
          <div className="nx-row">
            <Field label="Snapshots from">
              {(id) => (
                <Select id={id} data-testid="search-range" value={rangeValue} onChange={(v) => setRange(v)}>
                  {ranges.map((r) => (
                    <option key={r.value} value={r.value}>
                      {r.label}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            {rangeValue === "custom" && (
              <>
                <Field label="From">
                  {(id) => (
                    <TextInput
                      id={id}
                      type="date"
                      data-testid="search-from"
                      {...dateLimits}
                      value={from}
                      onChange={(v) => setFrom(v)}
                    />
                  )}
                </Field>
                <Field label="To">
                  {(id) => (
                    <TextInput
                      id={id}
                      type="date"
                      data-testid="search-to"
                      {...dateLimits}
                      value={to}
                      onChange={(v) => setTo(v)}
                    />
                  )}
                </Field>
              </>
            )}
            <Check
              type="checkbox"
              id="search-dirs"
              label="Also match folder names"
              checked={includeDirs}
              onChange={(v) => setIncludeDirs(v)}
            />
          </div>
          <details className="small nx-muted" data-testid="search-tips">
            <summary>Search tips</summary>
            <ul>
              <li>
                <code>*</code> matches any characters and <code>?</code> one character: <code>report*</code>,{" "}
                <code>*.xls</code>.
              </li>
              <li>A name without wildcards must match exactly. Case is ignored.</li>
              <li>
                Add a <code>/</code> to match the whole path, for example <code>Documents/*.xls</code>.
              </li>
              <li>Each row is one version of a file: the same content at the same path.</li>
              <li>A file found in several snapshots opens to list them; pick one to view or restore.</li>
            </ul>
          </details>
        </Panel>

        <Scopes
          scopes={scopes}
          selected={selected}
          total={allKeys.length}
          onToggle={toggle}
          onToggleSource={toggleSource}
          onAll={() => flip(allKeys, true)}
          onNone={() => flip(allKeys, false)}
        />

        <div className="nx-row">
          <span className="nx-end">
            {running ? (
              <Button variant="secondary" onClick={stop} data-testid="cancel-search">
                Cancel
              </Button>
            ) : (
              <Button
                type="submit"
                variant="primary"
                disabled={starting || !pattern.trim() || selected.size === 0}
                data-testid="start-search"
              >
                Search
              </Button>
            )}
          </span>
        </div>
      </form>

      <NoticeBar notice={notice} />

      {statuses && p && (
        <div data-testid="search-progress">
          {running ? (
            <>
              <Busy /> Searching: snapshot {p.snapshotsDone} of {p.snapshotsTotal}, {formatCount(p.directories)} folders
              read, {formatCount(rows.length)} found
              <ProgressBar
                now={p.snapshotsTotal ? (100 * p.snapshotsDone) / p.snapshotsTotal : 0}
                style={{ height: 6 }}
              />
            </>
          ) : (
            <>
              {statuses.some((s) => s.canceled) ? "Search canceled. " : ""}
              {formatCount(rows.length)} {rows.length === 1 ? "result" : "results"} in {p.snapshotsDone} of{" "}
              {p.snapshotsTotal} snapshots ({formatCount(p.directories)} folders read).{" "}
              <Button size="sm" variant="secondary" onClick={clear} data-testid="clear-results">
                Clear
              </Button>
            </>
          )}
        </div>
      )}
      {statuses
        ?.filter((s) => s.error)
        .map((s) => (
          <Notice key={s.id} kind="error">
            {s.error}
          </Notice>
        ))}
      {statuses?.some((s) => s.truncated) && (
        <Notice kind="warning">
          Too many matches, showing the first {formatCount(rows.length)}. Narrow the name or the date range.
        </Notice>
      )}
      {statuses && !running && rows.length === 0 && !statuses.some((s) => s.error) && (
        <Notice kind="info" data-testid="no-results">
          No matches in the selected snapshots.
        </Notice>
      )}

      {rows.length > 0 && (
        <>
          <DataTable
            label="search results"
            oneLine
            tight
            data={items}
            columns={columns}
            getRowId={(it) => it.id}
            paged={false}
            data-testid="search-results"
            rowProps={(it) =>
              it.kind === "parent"
                ? {
                    className: "nx-clickable",
                    tabIndex: 0,
                    "aria-expanded": isOpen(it.row.key),
                    "data-testid": "result-group",
                    onClick: () => flip1(it.row.key),
                    onKeyDown: (e) => {
                      if (e.key === "Enter" || e.key === " ") {
                        e.preventDefault();
                        flip1(it.row.key);
                      }
                    },
                  }
                : {}
            }
          />
          {rows.length > shown && (
            <div>
              <Muted>
                Showing {formatCount(shown)} of {formatCount(rows.length)}.{" "}
              </Muted>
              <Button size="sm" variant="secondary" onClick={() => setShown((n) => n + FIRST_ROWS * 4)}>
                Show more
              </Button>
            </div>
          )}
        </>
      )}
    </div>
  );
}
