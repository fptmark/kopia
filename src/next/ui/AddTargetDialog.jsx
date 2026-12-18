import {
  faBoxArchive,
  faBucket,
  faCloud,
  faDatabase,
  faFolder,
  faGlobe,
  faKey,
  faNetworkWired,
  faServer,
  faShareNodes,
} from "@fortawesome/free-solid-svg-icons";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import React, { useEffect, useState } from "react";
import Button from "react-bootstrap/Button";
import Collapse from "react-bootstrap/Collapse";
import Form from "react-bootstrap/Form";
import Modal from "react-bootstrap/Modal";
import OverlayTrigger from "react-bootstrap/OverlayTrigger";
import Tooltip from "react-bootstrap/Tooltip";
import { supportedProviders } from "../../components/SetupRepository";
import { errorMessage } from "../api";
import { useLoad } from "../hooks";
import { checkRepoExists, createTarget, repoAlgorithms } from "../repos";
import { Notice } from "./Feedback";
import { Field } from "./Form";
import { PROVIDER_DEFAULTS, ProviderConfigFields, normalizeProviderSettings, validateProviderFields } from "./ProviderConfigFields";
import { TIP_DELAY } from "./Verification";

// Neither this fork nor upstream Kopia ships real per-provider logos (upstream's own "providerIcon"
// button class only sets sizing, no image) -- these are our own stand-ins, picked for a reasonable
// semantic fit rather than brand accuracy.
const PROVIDER_ICONS = {
  filesystem: faFolder,
  gcs: faCloud,
  s3: faBucket,
  b2: faBoxArchive,
  azureBlob: faDatabase,
  sftp: faServer,
  rclone: faShareNodes,
  webdav: faGlobe,
  _server: faNetworkWired,
  _token: faKey,
};

// Shown on hover so a less-obvious option doesn't need a label long enough to explain itself.
const PROVIDER_TOOLTIPS = {
  filesystem:
    "A folder on this machine's disk, or a network share already mounted at the OS level (e.g. a NAS). " +
    "Kopia just needs the path -- no separate login happens here.",
  sftp: "Connects over SSH to a remote server -- the usual way to reach a NAS or server that isn't already mounted locally. Needs its own login.",
  rclone: "Delegates to an already-configured rclone remote, giving access to anything rclone supports (Dropbox, OneDrive, and dozens more).",
  webdav: "Connects over the WebDAV protocol -- common on NAS devices and some cloud storage. Needs its own login.",
  _server:
    "Connects to another Kopia server acting as a gateway, instead of talking to storage directly -- useful for giving this client access without handing it real storage credentials.",
  _token: "Paste a connection token (from `kopia repository status --show-connection-token`) instead of re-entering storage details and a password by hand.",
};

/**
 * Add a target: pick a display name and a storage type, fill in that type's own fields (reusing the
 * same per-provider editors the first-run repository wizard uses), then either create a brand-new
 * repository there or connect to one that already exists -- registered and connected under a
 * server-generated id. There is no "id" field anywhere in this dialog: it's an internal detail the
 * server picks, never something a person should have to invent.
 */
export function AddTargetDialog({ show, onClose, onAdded }) {
  const [step, setStep] = useState("type"); // "type" | "config" | "create" | "connect"
  const [displayName, setDisplayName] = useState("");
  const [provider, setProvider] = useState(null);
  const [providerSettings, setProviderSettings] = useState({});
  const [configErrors, setConfigErrors] = useState({});
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [verifying, setVerifying] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(null);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [hash, setHash] = useState("");
  const [encryption, setEncryption] = useState("");
  const [ecc, setEcc] = useState("");
  const [eccOverheadPercent, setEccOverheadPercent] = useState("0");
  const [splitter, setSplitter] = useState("");
  const [formatVersion, setFormatVersion] = useState("2");

  const algorithms = useLoad(repoAlgorithms, [], { enabled: show });

  useEffect(() => {
    if (show) {
      setStep("type");
      setDisplayName("");
      setProvider(null);
      setProviderSettings({});
      setConfigErrors({});
      setPassword("");
      setConfirmPassword("");
      setVerifying(false);
      setBusy(false);
      setError(null);
      setShowAdvanced(false);
      setHash("");
      setEncryption("");
      setEcc("");
      setEccOverheadPercent("0");
      setSplitter("");
      setFormatVersion("2");
    }
  }, [show]);

  useEffect(() => {
    if (algorithms.data && !hash) {
      setHash(algorithms.data.defaultHash);
      setEncryption(algorithms.data.defaultEncryption);
      setEcc(algorithms.data.defaultEcc);
      setSplitter(algorithms.data.defaultSplitter);
    }
    // eslint-disable-next-line @eslint-react/exhaustive-deps
  }, [algorithms.data]);

  const chooseProvider = (p) => {
    if (!displayName.trim()) {
      setError("Enter a display name first.");
      return;
    }
    setError(null);
    setProvider(p);
    setProviderSettings(PROVIDER_DEFAULTS[p] || {});
    setConfigErrors({});
    setStep("config");
  };

  const handleConfigNext = () => {
    const settings = normalizeProviderSettings(provider, providerSettings);
    if (settings !== providerSettings) {
      setProviderSettings(settings);
    }

    const errs = validateProviderFields(provider, settings);
    if (Object.keys(errs).length > 0) {
      setConfigErrors(errs);
      return;
    }
    setConfigErrors({});
    setError(null);

    if (provider === "_token" || provider === "_server") {
      setStep("connect");
      return;
    }

    setVerifying(true);
    checkRepoExists({ type: provider, config: settings })
      .then((exists) => setStep(exists ? "connect" : "create"))
      .catch((e) => setError(errorMessage(e)))
      .finally(() => setVerifying(false));
  };

  const submit = (req) => {
    setBusy(true);
    setError(null);
    createTarget({ displayName, clientOptions: { description: displayName }, ...req })
      .then(() => {
        onAdded();
        onClose();
      })
      .catch((e) => {
        setError(errorMessage(e));
        setBusy(false);
      });
  };

  const submitConnect = () => {
    if (provider === "_token") {
      submit({ token: providerSettings.token });
    } else if (provider === "_server") {
      submit({ apiServer: providerSettings, password });
    } else {
      submit({ storage: { type: provider, config: providerSettings }, password });
    }
  };

  const submitCreate = () => {
    if (password !== confirmPassword) {
      setError("Passwords don't match.");
      return;
    }

    submit({
      storage: { type: provider, config: providerSettings },
      password,
      options: {
        blockFormat: {
          version: parseInt(formatVersion, 10),
          hash,
          encryption,
          ecc,
          eccOverheadPercent: parseInt(eccOverheadPercent, 10),
        },
        objectFormat: { splitter },
      },
    });
  };

  const title = { type: "Add a target", config: "Storage configuration", create: "Create new repository", connect: "Connect to repository" }[step];

  return (
    <Modal show={show} onHide={onClose} size="lg" backdrop="static" keyboard={false}>
      <Modal.Header closeButton>
        <Modal.Title as="h2" className="fs-5">
          {title}
        </Modal.Title>
      </Modal.Header>
      <Modal.Body>
        {error && (
          <Notice kind="error" onClose={() => setError(null)}>
            {error}
          </Notice>
        )}

        {step === "type" && (
          <>
            <Field label="Display name" required help="A real, meaningful name, shown everywhere this target appears.">
              {(id) => (
                <Form.Control
                  id={id}
                  autoFocus
                  value={displayName}
                  onChange={(e) => setDisplayName(e.target.value)}
                  data-testid="add-target-display-name"
                />
              )}
            </Field>
            <div className="nx-field">
              <Form.Label className="form-label">Storage type</Form.Label>
              <div className="nx-provider-grid">
                {supportedProviders.map((p) => {
                  const button = (
                    <Button
                      key={p.provider}
                      variant="outline-primary"
                      className="nx-provider-btn"
                      onClick={() => chooseProvider(p.provider)}
                      data-testid={`add-target-provider-${p.provider}`}
                    >
                      <FontAwesomeIcon icon={PROVIDER_ICONS[p.provider] || faServer} className="nx-provider-btn-icon" />
                      <span>{p.description}</span>
                    </Button>
                  );
                  const tip = PROVIDER_TOOLTIPS[p.provider];
                  if (!tip) return button;
                  return (
                    <OverlayTrigger
                      key={p.provider}
                      placement="top"
                      delay={TIP_DELAY}
                      overlay={<Tooltip>{tip}</Tooltip>}
                    >
                      {button}
                    </OverlayTrigger>
                  );
                })}
              </div>
            </div>
          </>
        )}

        {step === "config" && (
          <ProviderConfigFields provider={provider} values={providerSettings} onChange={setProviderSettings} errors={configErrors} />
        )}

        {step === "create" && (
          <>
            <p>This storage doesn&apos;t have a repository yet. Choose a password to create one.</p>
            <Field label="Repository password" help="Used to encrypt the repository's contents. Optional -- leave blank to skip password protection.">
              {(id) => (
                <Form.Control
                  id={id}
                  autoFocus
                  type="password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  data-testid="add-target-password"
                />
              )}
            </Field>
            <Field label="Confirm password">
              {(id) => (
                <Form.Control
                  id={id}
                  type="password"
                  value={confirmPassword}
                  onChange={(e) => setConfirmPassword(e.target.value)}
                  data-testid="add-target-confirm-password"
                />
              )}
            </Field>
            {!password && (
              <Notice kind="warning">
                No password set -- anyone with access to this storage can read its contents. Only skip this for
                throwaway or already-otherwise-secured targets.
              </Notice>
            )}
            <Button variant="outline-secondary" size="sm" onClick={() => setShowAdvanced((s) => !s)}>
              {showAdvanced ? "Hide" : "Show"} Advanced Options
            </Button>
            <Collapse in={showAdvanced}>
              <div className="nx-advanced">
                {algorithms.data && (
                  <>
                    <Field label="Hash algorithm">
                      {(id) => (
                        <Form.Select id={id} value={hash} onChange={(e) => setHash(e.target.value)}>
                          {algorithms.data.hash.map((a) => (
                            <option key={a.id} value={a.id}>
                              {a.id}
                            </option>
                          ))}
                        </Form.Select>
                      )}
                    </Field>
                    <Field label="Encryption algorithm">
                      {(id) => (
                        <Form.Select id={id} value={encryption} onChange={(e) => setEncryption(e.target.value)}>
                          {algorithms.data.encryption.map((a) => (
                            <option key={a.id} value={a.id}>
                              {a.id}
                            </option>
                          ))}
                        </Form.Select>
                      )}
                    </Field>
                    <Field label="Splitter">
                      {(id) => (
                        <Form.Select id={id} value={splitter} onChange={(e) => setSplitter(e.target.value)}>
                          {algorithms.data.splitter.map((a) => (
                            <option key={a.id} value={a.id}>
                              {a.id}
                            </option>
                          ))}
                        </Form.Select>
                      )}
                    </Field>
                    <Field label="Repository format">
                      {(id) => (
                        <Form.Select id={id} value={formatVersion} onChange={(e) => setFormatVersion(e.target.value)}>
                          <option value="2">Latest format</option>
                          <option value="1">Legacy format compatible with v0.8</option>
                        </Form.Select>
                      )}
                    </Field>
                  </>
                )}
              </div>
            </Collapse>
          </>
        )}

        {step === "connect" && (
          <>
            {provider !== "_token" && (
              <Field
                label={provider === "_server" ? "Server password" : "Repository password"}
                help="This storage already has a repository -- enter its password to connect. Leave blank if it has none."
              >
                {(id) => (
                  <Form.Control
                    id={id}
                    autoFocus
                    type="password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    data-testid="add-target-password"
                  />
                )}
              </Field>
            )}
          </>
        )}
      </Modal.Body>
      <Modal.Footer>
        {step === "type" && (
          <Button variant="secondary" onClick={onClose}>
            Cancel
          </Button>
        )}
        {step === "config" && (
          <Button variant="primary" onClick={handleConfigNext} disabled={verifying} data-testid="add-target-submit">
            {verifying ? "Checking…" : "Next"}
          </Button>
        )}
        {step === "create" && (
          <>
            <Button variant="secondary" onClick={() => setStep("config")}>
              Back
            </Button>
            <Button
              variant="primary"
              onClick={submitCreate}
              disabled={busy}
              data-testid="add-target-submit"
            >
              {busy ? "Creating…" : "Create Target"}
            </Button>
          </>
        )}
        {step === "connect" && (
          <>
            <Button variant="secondary" onClick={() => setStep(provider === "_token" || provider === "_server" ? "type" : "config")}>
              Back
            </Button>
            <Button
              variant="primary"
              onClick={submitConnect}
              disabled={busy}
              data-testid="add-target-submit"
            >
              {busy ? "Adding…" : "Add Target"}
            </Button>
          </>
        )}
      </Modal.Footer>
    </Modal>
  );
}
