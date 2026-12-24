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

/** One target's cache: where it is, how big each part is, and Clear for the parts that can be emptied. */
function TargetCache({ cache, onChanged, notice }) {
  const { busy, run } = useAction(notice);
  const [clearing, setClearing] = useState(null); // the part being confirmed
  const base2 = !!use(UIPreferencesContext).bytesStringBase2;

  const clear = () =>
    run(() => clearCache(cache.repoId, clearing), {
      ok: (r) =>
        `Cleared the ${PART_TITLES[clearing]} cache of ${cache.name}: ${sizeDisplayName(r.freedBytes, base2)} freed.`,
      fail: "Not cleared",
      then: onChanged,
    }).then(() => setClearing(null));

  const columns = [
    {
      id: "part",
      header: "Part",
      accessor: (f) => f.label,
      cell: (f) => <span title={CACHE_PART_ABOUT[f.name]}>{f.label}</span>,
    },
    { id: "size", header: "Size", align: "end", accessor: (f) => f.bytes, cell: (f) => <SizeText bytes={f.bytes} /> },
    { id: "files", header: "Files", align: "end", accessor: (f) => f.files, cell: (f) => <CountText n={f.files} /> },
    {
      id: "actions",
      header: "",
      align: "end",
      cell: (f) =>
        f.clearable ? (
          <Button
            size="sm"
            variant="secondary"
            disabled={busy || f.bytes === 0}
            onClick={() => setClearing(f.name)}
            data-testid={`clear-${cache.repoId}-${f.name}`}
          >
            Clear
          </Button>
        ) : null,
    },
  ];

  return (
    <Panel title={cache.name} note="Local copies of data from this target.">
      <div className="nx-stack" data-testid={"cache-" + cache.repoId}>
        {cache.directory ? (
          <div className="nx-row">
            <PathText>{cache.directory}</PathText>
            <Button size="sm" variant="secondary" onClick={() => copyText(cache.directory)}>
              Copy
            </Button>
          </div>
        ) : (
          <Muted>This target keeps no cache.</Muted>
        )}
        {cache.directory && (
          <>
            <Stats>
              <Stat label="Size" value={<SizeText bytes={cache.bytes} />} />
              <Stat
                label="File data limit"
                value={<SizeText bytes={cache.contentLimitBytes} />}
                note="oldest removed past this"
              />
              <Stat label="Listings limit" value={<SizeText bytes={cache.metadataLimitBytes} />} />
            </Stats>
            <DataTable
              label={cache.name + " cache"}
              data={cache.folders}
              columns={columns}
              getRowId={(f) => f.name}
              paged={false}
              compact
            />
          </>
        )}
      </div>
      <ConfirmDialog
        show={!!clearing}
        title={`Clear the ${PART_TITLES[clearing] ?? ""} cache of ${cache.name}?`}
        confirmLabel="Clear"
        busy={busy}
        onCancel={() => setClearing(null)}
        onConfirm={clear}
      >
        <p>
          This removes the local copies of {PART_TITLES[clearing]} (
          <SizeText bytes={cache.folders.find((f) => f.name === clearing)?.bytes ?? 0} />
          ). Nothing on the target changes. The next read of that data is slower while it is fetched again.
        </p>
      </ConfirmDialog>
    </Panel>
  );
}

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

/** The Preferences tab for the local caches. */
export function Caches() {
  const state = useLoad(loadCaches, [], { refreshMs: POLL.lazy });
  const notice = useNotice();

  return (
    <div className="nx-stack">
      <NoticeBar notice={notice} />
      <Loaded state={state}>
        {(d) => (
          <>
            <CacheTotals caches={d.caches} />
            {d.caches.map((c) => (
              <TargetCache key={c.repoId} cache={c} notice={notice} onChanged={state.reload} />
            ))}
          </>
        )}
      </Loaded>
    </div>
  );
}
