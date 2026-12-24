import React, { use, useState } from "react";
import Button from "react-bootstrap/Button";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { CACHE_PART_ABOUT, cacheTotals, clearCache, loadCaches } from "../caches";
import { copyText, sizeDisplayName } from "../format";
import { POLL, useAction, useLoad, useNotice } from "../hooks";
import {
  ConfirmDialog,
  CountText,
  DataTable,
  Loaded,
  Muted,
  NoticeBar,
  Panel,
  PathText,
  SizeText,
  Stat,
  Stats,
} from "../ui";

const PART_TITLES = { contents: "file data", metadata: "folder listings" };

const partBytes = (cache, name) => cache.folders?.find((f) => f.name === name)?.bytes ?? 0;

/** What every target's cache adds up to, so the disk it takes is visible at a glance. */
function CacheTotals({ caches }) {
  const t = cacheTotals(caches);
  return (
    <Panel title="All targets" note="Local copies of data from the targets, on this computer.">
      <div data-testid="cache-totals">
        <Stats>
          <Stat label="Total" value={<SizeText bytes={t.total} />} />
          <Stat label="File data" value={<SizeText bytes={t.fileData} />} note="only while a snapshot is mounted" />
          <Stat label="Folder listings" value={<SizeText bytes={t.listings} />} />
          <Stat label="Index and other" value={<SizeText bytes={t.other} />} />
        </Stats>
      </div>
    </Panel>
  );
}

/** Everything about one target's cache: where it is, its limits, and what each part is for. */
function CacheDetails({ cache }) {
  if (!cache.directory) {
    return <Muted>This target keeps no cache.</Muted>;
  }
  const columns = [
    { id: "part", header: "Part", accessor: (f) => f.label },
    { id: "size", header: "Size", align: "end", accessor: (f) => f.bytes, cell: (f) => <SizeText bytes={f.bytes} /> },
    { id: "files", header: "Files", align: "end", accessor: (f) => f.files, cell: (f) => <CountText n={f.files} /> },
    { id: "about", header: "What it is", cell: (f) => <span className="nx-muted">{CACHE_PART_ABOUT[f.name]}</span> },
  ];
  return (
    <div className="nx-stack" data-testid={"cache-details-" + cache.repoId}>
      <div className="nx-row">
        <PathText>{cache.directory}</PathText>
        <Button size="sm" variant="secondary" onClick={() => copyText(cache.directory)}>
          Copy path
        </Button>
      </div>
      <Stats>
        <Stat
          label="File data limit"
          value={<SizeText bytes={cache.contentLimitBytes} />}
          note="oldest removed past this"
        />
        <Stat label="Folder listings limit" value={<SizeText bytes={cache.metadataLimitBytes} />} />
      </Stats>
      <DataTable
        label={cache.name + " cache parts"}
        data={cache.folders}
        columns={columns}
        getRowId={(f) => f.name}
        paged={false}
        compact
      />
    </div>
  );
}

/** The Preferences tab for the local caches: one row per target, Clear for what can be emptied, and a click to drill in. */
export function Caches() {
  const state = useLoad(loadCaches, [], { refreshMs: POLL.lazy });
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const [expanded, setExpanded] = useState(() => new Set());
  const [clearing, setClearing] = useState(null); // { cache, part } being confirmed
  const base2 = !!use(UIPreferencesContext).bytesStringBase2;

  const toggle = (id) =>
    setExpanded((set) => {
      const next = new Set(set);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });

  const clear = () =>
    run(() => clearCache(clearing.cache.repoId, clearing.part), {
      ok: (r) =>
        `Cleared the ${PART_TITLES[clearing.part]} cache of ${clearing.cache.name}: ${sizeDisplayName(r.freedBytes, base2)} freed.`,
      fail: "Not cleared",
      then: state.reload,
    }).then(() => setClearing(null));

  const clearButton = (c, part, label) => (
    <Button
      size="sm"
      variant="secondary"
      disabled={busy || !c.directory || partBytes(c, part) === 0}
      onClick={() => setClearing({ cache: c, part })}
      data-testid={`clear-${c.repoId}-${part}`}
    >
      {label}
    </Button>
  );

  const columns = [
    {
      id: "target",
      header: "Target",
      accessor: (c) => c.name,
      cell: (c) => (
        <div>
          <div>{c.name}</div>
          <div className="small">
            {c.directory ? <PathText wrap>{c.directory}</PathText> : <Muted>keeps no cache</Muted>}
          </div>
        </div>
      ),
    },
    {
      id: "size",
      header: "Size",
      align: "end",
      accessor: (c) => c.bytes,
      cell: (c) => <SizeText bytes={c.bytes} />,
    },
    {
      id: "fileData",
      header: "File data",
      align: "end",
      accessor: (c) => partBytes(c, "contents"),
      cell: (c) => <SizeText bytes={partBytes(c, "contents")} />,
    },
    {
      id: "listings",
      header: "Folder listings",
      align: "end",
      accessor: (c) => partBytes(c, "metadata"),
      cell: (c) => <SizeText bytes={partBytes(c, "metadata")} />,
    },
    {
      id: "actions",
      header: "",
      align: "end",
      interactive: true,
      cell: (c) => (
        <span className="nx-inline nx-nowrap">
          {clearButton(c, "contents", "Clear file data")}
          {clearButton(c, "metadata", "Clear folder listings")}
          <Button
            size="sm"
            variant="secondary"
            aria-expanded={expanded.has(c.repoId)}
            onClick={() => toggle(c.repoId)}
            data-testid={"details-" + c.repoId}
          >
            {expanded.has(c.repoId) ? "Hide details" : "Details"}
          </Button>
        </span>
      ),
    },
  ];

  return (
    <div className="nx-stack">
      <NoticeBar notice={notice} />
      <Loaded state={state}>
        {(d) => (
          <>
            <CacheTotals caches={d.caches} />
            <DataTable
              label="caches"
              data={d.caches}
              columns={columns}
              getRowId={(c) => c.repoId}
              paged={false}
              emptyText="No target is connected."
              rowProps={(c) => ({
                className: "nx-clickable",
                onClick: () => toggle(c.repoId),
                "data-testid": "cache-" + c.repoId,
              })}
              rowDetail={(c) => expanded.has(c.repoId) && <CacheDetails cache={c} />}
            />
          </>
        )}
      </Loaded>
      <ConfirmDialog
        show={!!clearing}
        title={`Clear the ${PART_TITLES[clearing?.part] ?? ""} cache of ${clearing?.cache.name ?? ""}?`}
        confirmLabel="Clear"
        busy={busy}
        onCancel={() => setClearing(null)}
        onConfirm={clear}
      >
        <p>
          This removes the local copies of {PART_TITLES[clearing?.part]} (
          <SizeText bytes={clearing ? partBytes(clearing.cache, clearing.part) : 0} />
          ). Nothing on the target changes. The next read of that data is slower while it is fetched again.
        </p>
      </ConfirmDialog>
    </div>
  );
}
