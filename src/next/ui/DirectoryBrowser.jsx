import { faFolder, faFolderOpen, faLevelUpAlt } from "@fortawesome/free-solid-svg-icons";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import PropTypes from "prop-types";
import React, { useEffect, useState } from "react";
import Button from "react-bootstrap/Button";
import ListGroup from "react-bootstrap/ListGroup";
import Modal from "react-bootstrap/Modal";
import Spinner from "react-bootstrap/Spinner";
import { errorMessage } from "../api";
import { listDirectory } from "../paths";
import { Notice } from "./Feedback";

/**
 * A folder picker that browses the server's own filesystem via /api/v1/paths/list, for use where
 * there's no Electron desktop wrapper (and so no window.kopiaUI.selectDirectory native picker) --
 * e.g. the plain web build of the server's UI.
 */
export function DirectoryBrowseDialog({ show, initialPath, onSelect, onClose }) {
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(null);
  const [listing, setListing] = useState(null);

  const load = (path) => {
    setLoading(true);
    setError(null);
    listDirectory(path)
      .then(setListing)
      .catch((e) => setError(errorMessage(e)))
      .finally(() => setLoading(false));
  };

  useEffect(() => {
    if (show) {
      setListing(null);
      load(initialPath || "");
    }
    // eslint-disable-next-line @eslint-react/exhaustive-deps
  }, [show]);

  return (
    <Modal show={show} onHide={onClose}>
      <Modal.Header closeButton>
        <Modal.Title as="h2" className="fs-5">
          Choose a directory
        </Modal.Title>
      </Modal.Header>
      <Modal.Body>
        {error && (
          <Notice kind="error" className="mb-2">
            {error}
          </Notice>
        )}
        <div className="d-flex align-items-center gap-2 mb-2">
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
        </div>
        {loading ? (
          <Spinner animation="border" size="sm" />
        ) : (
          listing && (
            <ListGroup style={{ maxHeight: "16rem", overflowY: "auto" }}>
              {listing.entries.length === 0 && (
                <ListGroup.Item disabled>No subdirectories here</ListGroup.Item>
              )}
              {listing.entries.map((e) => (
                <ListGroup.Item key={e.path} action onClick={() => load(e.path)}>
                  <FontAwesomeIcon icon={faFolder} className="me-2" />
                  {e.name}
                </ListGroup.Item>
              ))}
            </ListGroup>
          )
        )}
      </Modal.Body>
      <Modal.Footer>
        <Button variant="secondary" onClick={onClose}>
          Cancel
        </Button>
        <Button variant="primary" disabled={!listing} onClick={() => onSelect(listing.path)}>
          <FontAwesomeIcon icon={faFolderOpen} className="me-1" />
          Select This Folder
        </Button>
      </Modal.Footer>
    </Modal>
  );
}

DirectoryBrowseDialog.propTypes = {
  show: PropTypes.bool.isRequired,
  initialPath: PropTypes.string,
  onSelect: PropTypes.func.isRequired,
  onClose: PropTypes.func.isRequired,
};

/** A "Browse…" button that opens a DirectoryBrowseDialog and reports the chosen path via onSelect. */
export function DirectoryBrowseButton({ path, onSelect }) {
  const [show, setShow] = useState(false);

  return (
    <>
      <Button size="sm" onClick={() => setShow(true)} title="Browse for a directory">
        <FontAwesomeIcon icon={faFolderOpen} />
      </Button>
      <DirectoryBrowseDialog
        show={show}
        initialPath={path}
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
};
