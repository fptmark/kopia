import React, { use, useState } from "react";
import Button from "react-bootstrap/Button";
import { compactDatabase, checkDatabase, DATABASE_ABOUT, DATABASE_TITLES, loadDatabases } from "../databases";
import { UIPreferencesContext } from "../../contexts/UIPreferencesContext";
import { copyText, plural, sizeDisplayName } from "../format";
import { POLL, useAction, useLoad, useNotice } from "../hooks";
import {
  ConfirmDialog,
  CountText,
  DataTable,
  DateTimeText,
  Loaded,
  Muted,
  NoticeBar,
  Panel,
  PathText,
  SizeText,
  Stat,
  Stats,
} from "../ui";

/** One database: where it is, how big, what is in it, its backup copy, and Compact / Check. */
function Database({ db, onChanged, notice }) {
  const { busy, run } = useAction(notice);
  const [compacting, setCompacting] = useState(false);
  const base2 = !!use(UIPreferencesContext).bytesStringBase2;
  const size = (n) => sizeDisplayName(n, base2);

  const compact = () =>
    run(() => compactDatabase(db.name), {
      ok: (r) =>
        `Compacted the ${DATABASE_TITLES[db.name].toLowerCase()}: ${size(r.beforeBytes)} to ${size(r.afterBytes)}.`,
      fail: "Not compacted",
      then: onChanged,
    }).then(() => setCompacting(false));

  const check = () =>
    run(() => checkDatabase(db.name), {
      ok: (r) =>
        r.problems?.length
          ? {
              kind: "error",
              text: `The ${DATABASE_TITLES[db.name].toLowerCase()} has ${plural(r.problems.length, "problem")}: ${r.problems.slice(0, 3).join("; ")}`,
            }
          : `The ${DATABASE_TITLES[db.name].toLowerCase()} is sound.`,
      fail: "Not checked",
    });

  const columns = [
    { id: "name", header: "Table", accessor: (t) => t.name },
    { id: "rows", header: "Rows", align: "end", accessor: (t) => t.rows, cell: (t) => <CountText n={t.rows} /> },
  ];

  return (
    <Panel
      title={DATABASE_TITLES[db.name]}
      note={DATABASE_ABOUT[db.name]}
      actions={
        <>
          <Button size="sm" variant="secondary" disabled={busy} onClick={check} data-testid={"check-" + db.name}>
            Check
          </Button>
          <Button
            size="sm"
            variant="secondary"
            disabled={busy}
            onClick={() => setCompacting(true)}
            data-testid={"compact-" + db.name}
          >
            Compact
          </Button>
        </>
      }
    >
      <div className="nx-stack">
        <div className="nx-row">
          <PathText>{db.path}</PathText>
          <Button size="sm" variant="secondary" onClick={() => copyText(db.path)}>
            Copy
          </Button>
        </div>
        <Stats>
          <Stat label="Size" value={<SizeText bytes={db.sizeBytes} />} />
          <Stat label="Log" value={<SizeText bytes={db.walBytes} />} note="recent changes not yet folded in" />
          <Stat label="Free space" value={<SizeText bytes={db.freeBytes} />} note="what Compact gives back" />
          <Stat label="Schema" value={"v" + db.schemaVersion} note={db.journalMode + " mode"} />
          {db.retentionDays > 0 && (
            <Stat label="History kept" value={plural(db.retentionDays, "day")} note="older tasks are removed" />
          )}
        </Stats>
        <div data-testid={"backup-" + db.name}>
          <span className="nx-help">Backup copy: </span>
          {db.backup?.path ? (
            db.backup.exists ? (
              <>
                <PathText>{db.backup.path}</PathText> · <SizeText bytes={db.backup.sizeBytes} /> ·{" "}
                <DateTimeText value={db.backup.modifiedAt} ago />
              </>
            ) : (
              <>
                <PathText>{db.backup.path}</PathText> <Muted>not written yet</Muted>
              </>
            )
          ) : (
            <Muted>none configured</Muted>
          )}
        </div>
        <DataTable
          label={db.name + " tables"}
          data={db.tables}
          columns={columns}
          getRowId={(t) => t.name}
          paged={false}
          compact
        />
      </div>
      <ConfirmDialog
        show={compacting}
        title={"Compact the " + DATABASE_TITLES[db.name].toLowerCase() + "?"}
        confirmLabel="Compact"
        busy={busy}
        onCancel={() => setCompacting(false)}
        onConfirm={compact}
      >
        <p>
          This rewrites the file without its free space (<SizeText bytes={db.freeBytes} />) and empties its log.
          Anything that needs this database waits while it runs, which can take a while for a large one. No data is
          removed.
        </p>
      </ConfirmDialog>
    </Panel>
  );
}

/** The Preferences tab for the server's two databases. */
export function Databases() {
  const state = useLoad(loadDatabases, [], { refreshMs: POLL.lazy });
  const notice = useNotice();

  return (
    <div className="nx-stack">
      <NoticeBar notice={notice} />
      <Loaded state={state}>
        {(dbs) => dbs.map((db) => <Database key={db.name} db={db} notice={notice} onChanged={state.reload} />)}
      </Loaded>
    </div>
  );
}
