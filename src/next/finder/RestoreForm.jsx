import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import Collapse from "react-bootstrap/Collapse";
import InputGroup from "react-bootstrap/InputGroup";
import { Link } from "react-router";
import { joinPath, RESTORE_DEFAULTS, restoreRequest, startRestore } from "../browse";
import { useAction, useNotice } from "../hooks";
import {
  Check,
  ConfirmDialog,
  Field,
  FormBox,
  FormSection,
  FromLink,
  Muted,
  Notice,
  Panel,
  SwitchField,
  TextInput,
} from "../ui";
import { DirectoryBrowseButton } from "../ui/DirectoryBrowser";

const SWITCHES = [
  ["incremental", "Skip previously restored files and symlinks"],
  ["continueOnErrors", "Continue on errors", "When a restore error occurs, try to go on instead of stopping at once."],
  ["restoreOwnership", "Restore file ownership"],
  ["restorePermissions", "Restore file permissions"],
  ["restoreModTimes", "Restore file modification time"],
  ["overwriteFiles", "Overwrite files"],
  ["overwriteDirectories", "Overwrite folders"],
  ["overwriteSymlinks", "Overwrite symbolic links"],
  ["writeFilesAtomically", "Write files atomically"],
  ["writeSparseFiles", "Write sparse files"],
];
const OVERWRITES = ["overwriteFiles", "overwriteDirectories", "overwriteSymlinks"];

/**
 * Restores a snapshot folder, or the entries ticked in it (items), to another folder, a .zip or .tar file -- or, when
 * the snapshot's source is known (originalPath), back where it was taken from, replacing what is there. Replacing
 * is asked about first. what names it in that question ("the snapshot of Dec 27"). summary says in a line what is
 * being restored and from when; the many switches stay folded away under Options until asked for.
 */
export function RestoreForm({ oid, repoID, items = [], originalPath, what = "this snapshot", summary }) {
  const [form, setForm] = useState(RESTORE_DEFAULTS);
  const [showOptions, setShowOptions] = useState(false);
  const [started, setStarted] = useState([]);
  const [asking, setAsking] = useState(false);
  const notice = useNotice();
  const { busy, run } = useAction(notice);
  const set = (k) => (v) => setForm((f) => ({ ...f, [k]: v }));
  const original = form.where === "original" && !!originalPath;
  const destination = original ? originalPath : form.destination.trim();

  // putting it back where it was means replacing what is there; back to elsewhere is no overwrite unless asked
  const where = (w) =>
    setForm((f) => ({ ...f, where: w, ...Object.fromEntries(OVERWRITES.map((k) => [k, w === "original"])) }));

  const start = () => {
    setAsking(false);
    notice.clear();
    const requests = items.length
      ? items.map((it) => restoreRequest(it.obj, { ...form, destination: joinPath(destination, it.name) }))
      : [restoreRequest(oid, { ...form, destination })];
    run(() => Promise.all(requests.map((r) => startRestore(r, repoID))), {
      fail: "Not started",
      then: (rs) => setStarted(rs.map((x) => x.id)),
    });
  };

  const submit = () => {
    if (!destination) {
      notice.error("Enter where to restore to.");
      return;
    }
    if (items.length && /\.(zip|tar)$/.test(destination)) {
      notice.error("Zip and tar hold the whole folder. Untick the entries, or restore into a folder.");
      return;
    }
    if (original) {
      setAsking(true);
    } else {
      start();
    }
  };

  if (started.length) {
    return (
      <div className="nx-stack">
        <Notice kind="success">
          {started.length === 1 ? (
            <FromLink to={"/tasks/" + started[0]}>Open the task</FromLink>
          ) : (
            <>
              {started.length} restores are running. <Link to="/tasks">Open Tasks</Link>
            </>
          )}
        </Notice>
        <div>
          <Button variant="secondary" onClick={() => setStarted([])}>
            Restore again
          </Button>
        </div>
      </div>
    );
  }

  const zip = !original && form.destination.trim().endsWith(".zip");
  const toWhat = items.length ? "the " + items.length + " selected items" : what;

  return (
    <FormBox onSubmit={submit}>
      <Panel>
        {summary && (
          <p data-testid="restore-summary">
            <strong>{summary}</strong>
          </p>
        )}
        {originalPath && (
          <FormSection title="Restore to">
            <Check
              type="radio"
              id="restore-other"
              name="restore-where"
              label="Another folder, or a .zip or .tar file"
              checked={!original}
              onChange={() => where("other")}
            />
            <Check
              type="radio"
              id="restore-original"
              name="restore-where"
              label="The original location, replacing what is there"
              checked={original}
              onChange={() => where("original")}
            />
          </FormSection>
        )}
        {original ? (
          <p data-testid="original-path">
            <Muted>Back into</Muted> {originalPath}
          </p>
        ) : (
          <Field
            label={items.length ? "Destination folder" : "Destination"}
            help={items.length ? undefined : "A folder. End with .zip or .tar for one file."}
            error={notice.message?.text}
          >
            {(id) => (
              <InputGroup>
                <TextInput
                  id={id}
                  autoFocus
                  placeholder="enter destination path"
                  value={form.destination}
                  onChange={set("destination")}
                />
                {window.kopiaUI ? (
                  <Button variant="secondary" onClick={() => window.kopiaUI.selectDirectory(set("destination"))}>
                    Choose
                  </Button>
                ) : (
                  <DirectoryBrowseButton path={form.destination} onSelect={set("destination")} canCreate />
                )}
              </InputGroup>
            )}
          </Field>
        )}
        {original && notice.message && <Notice kind={notice.message.kind}>{notice.message.text}</Notice>}
        {zip && (
          <SwitchField
            label="Disable ZIP compression"
            help="Do not compress when restoring to a ZIP file (faster)."
            checked={form.uncompressedZip}
            onChange={set("uncompressedZip")}
          />
        )}
        <div>
          <Button
            variant="outline-secondary"
            size="sm"
            aria-expanded={showOptions}
            onClick={() => setShowOptions((v) => !v)}
            data-testid="restore-options"
          >
            {showOptions ? "Hide" : "Show"} options
          </Button>
        </div>
        <Collapse in={showOptions}>
          <div className="nx-stack">
            <div className="row">
              {SWITCHES.map(([k, label, help]) => (
                <div className="col-md-6" key={k}>
                  <SwitchField label={label} help={help} checked={form[k]} onChange={set(k)} />
                </div>
              ))}
            </div>
            <FormSection title="Shallow restore">
              <div className="row">
                <div className="col-md-6">
                  <Field label="Shallow restore at depth">
                    {(id) => (
                      <TextInput
                        id={id}
                        type="number"
                        min="0"
                        value={form.restoreDirEntryAtDepth}
                        onChange={set("restoreDirEntryAtDepth")}
                      />
                    )}
                  </Field>
                </div>
                <div className="col-md-6">
                  <Field label="Minimal file size for shallow restore">
                    {(id) => (
                      <TextInput
                        id={id}
                        type="number"
                        min="0"
                        value={form.minSizeForPlaceholder}
                        onChange={set("minSizeForPlaceholder")}
                      />
                    )}
                  </Field>
                </div>
              </div>
            </FormSection>
          </div>
        </Collapse>
      </Panel>
      <Button variant="primary" type="submit" disabled={busy} data-testid="submit-button">
        Restore
      </Button>
      <ConfirmDialog
        show={asking}
        title="Restore over the original?"
        confirmLabel="Restore and overwrite"
        danger
        busy={busy}
        onConfirm={start}
        onCancel={() => setAsking(false)}
      >
        <p>
          This puts {toWhat} back into <strong>{originalPath}</strong>, replacing the files and folders that are there
          now with the backed-up versions.
        </p>
        <p>Anything that exists now but not in the snapshot is left as it is.</p>
      </ConfirmDialog>
    </FormBox>
  );
}
