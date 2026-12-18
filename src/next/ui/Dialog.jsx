import React from "react";
import Modal from "react-bootstrap/Modal";

/**
 * The one dialog frame: a titled box with a close button, the content as children and an optional footer
 * (usually buttons). onClose is called for Escape, the close button and a click outside; pass a function
 * that ignores it while busy to keep the dialog open. Other props (size, scrollable, backdrop, ...) go to
 * the underlying modal; bodyProps go to the content area (e.g. a data-testid).
 */
export function Dialog({ title, onClose, footer, children, show = true, bodyProps, ...rest }) {
  return (
    <Modal show={show} onHide={onClose} {...rest}>
      <Modal.Header closeButton>
        <Modal.Title as="h2" className="fs-5">
          {title}
        </Modal.Title>
      </Modal.Header>
      <Modal.Body {...bodyProps}>{children}</Modal.Body>
      {footer && <Modal.Footer>{footer}</Modal.Footer>}
    </Modal>
  );
}
