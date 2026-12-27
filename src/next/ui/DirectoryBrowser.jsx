import { faFolder, faFolderOpen, faFolderPlus, faLevelUpAlt } from "@fortawesome/free-solid-svg-icons";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import PropTypes from "prop-types";
import React, { useEffect, useState } from "react";
import Button from "react-bootstrap/Button";
import InputGroup from "react-bootstrap/InputGroup";
import ListGroup from "react-bootstrap/ListGroup";
import { createDirectory, listDirectory } from "../paths";
import { useAction, useNotice } from "../hooks";
import { Busy, NoticeBar } from "./Feedback";
import { Dialog } from "./Dialog";
import { TextInput } from "./Form";

/**
 * A folder picker that browses the server's own filesystem via /api/v1/paths/list, for use where
 * there's no Electron desktop wrapper (and so no window.kopiaUI.selectDirectory native picker) --
 * e.g. the plain web build of the server's UI. canCreate adds a New folder control, for choosing where something
 * will be stored rather than what already exists.
 */
export function DirectoryBrowseDialog({ show, initialPath, onSelect, onClose, canCreate = false }) {
  const notice = useNotice();
  const { busy: loading, run } = useAction(notice);
  const [listing, setListing] = useState(null);
  const [newName, setNewName] = useState(null); // null: not creating; else the name being typed

  const load = (path) => {
    notice.clear();
    run(() => listDirectory(path), { fail: "", then: setListing });
  };

  useEffect(() => {
    if (show) {
      setListing(null);
      setNewName(null);
      load(initialPath || "");
    }
    // eslint-disable-next-line @eslint-react/exhaustive-deps
  }, [show]);

  const create = () =>
    run(() => createDirectory(listing.path, newName.trim()), {
      fail: "Folder not created",
      then: (path) => {
        setNewName(null);
        load(path); // open it, so Select This Folder picks the new one
      },
    });

  return (
    <Dialog
      title="Choose a directory"
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={!listing} onClick={() => onSelect(listing.path)}>
            <FontAwesomeIcon icon={faFolderOpen} className="nx-lead-icon" />
            Select This Folder
          </Button>
        </>
      }
      show={show}
      onClose={onClose}
    >
      <NoticeBar notice={notice} />
      <div className="nx-dir-path">
        <Button
          size="sm"
          variant="outline-secondary"
          disabled={!listing?.parent || loading}
          onClick={() => load(listing.parent)}
          title="Go to parent directory"
        >
          <FontAwesomeIcon icon={faLevelUpAlt} />
        </Button>
        <code className="text-truncate">{listing?.path ?? ""}</code>
        {canCreate && newName === null && (
          <Button
            size="sm"
            variant="outline-secondary"
            className="nx-end"
            disabled={!listing || loading}
            onClick={() => setNewName("")}
            data-testid="new-folder"
          >
            <FontAwesomeIcon icon={faFolderPlus} className="nx-lead-icon" />
            New folder
          </Button>
        )}
      </div>
      {canCreate && newName !== null && (
        <InputGroup className="nx-dir-new">
          <TextInput
            autoFocus
            placeholder="name of the new folder"
            value={newName}
            data-testid="new-folder-name"
            onChange={setNewName}
            onKeyDown={(e) => e.key === "Enter" && newName.trim() && !loading && create()}
          />
          <Button
            variant="primary"
            disabled={!newName.trim() || loading}
            onClick={create}
            data-testid="new-folder-create"
          >
            Create
          </Button>
          <Button variant="secondary" onClick={() => setNewName(null)}>
            Cancel
          </Button>
        </InputGroup>
      )}
      {loading ? (
        <Busy />
      ) : (
        listing && (
          <ListGroup style={{ maxHeight: "16rem", overflowY: "auto" }}>
            {listing.entries.length === 0 && <ListGroup.Item disabled>No subdirectories here</ListGroup.Item>}
            {listing.entries.map((e) => (
              <ListGroup.Item key={e.path} action onClick={() => load(e.path)}>
                <FontAwesomeIcon icon={faFolder} className="nx-lead-icon" />
                {e.name}
              </ListGroup.Item>
            ))}
          </ListGroup>
        )
      )}
    </Dialog>
  );
}

DirectoryBrowseDialog.propTypes = {
  show: PropTypes.bool.isRequired,
  initialPath: PropTypes.string,
  onSelect: PropTypes.func.isRequired,
  onClose: PropTypes.func.isRequired,
  canCreate: PropTypes.bool,
};

/** A "Browse…" button that opens a DirectoryBrowseDialog and reports the chosen path via onSelect. */
export function DirectoryBrowseButton({ path, onSelect, canCreate = false }) {
  const [show, setShow] = useState(false);

  return (
    <>
      <Button size="sm" onClick={() => setShow(true)} title="Browse for a directory">
        <FontAwesomeIcon icon={faFolderOpen} />
      </Button>
      <DirectoryBrowseDialog
        show={show}
        initialPath={path}
        canCreate={canCreate}
        onClose={() => setShow(false)}
        onSelect={(p) => {
          setShow(false);
          onSelect(p);
        }}
      />
    </>
  );
}

DirectoryBrowseButton.propTypes = {
  path: PropTypes.string,
  onSelect: PropTypes.func.isRequired,
  canCreate: PropTypes.bool,
};
