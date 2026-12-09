import React, { useEffect, useRef, useState } from "react";
import Button from "react-bootstrap/Button";
import Collapse from "react-bootstrap/Collapse";
import Form from "react-bootstrap/Form";
import Modal from "react-bootstrap/Modal";
import { supportedProviders } from "../../components/SetupRepository";
import { errorMessage } from "../api";
import { useLoad } from "../hooks";
import { checkRepoExists, createTarget, repoAlgorithms } from "../repos";
import { Notice } from "./Feedback";
import { Field } from "./Form";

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

  const configRef = useRef(null);
  const algorithms = useLoad(repoAlgorithms, [], { enabled: show });

  useEffect(() => {
    if (show) {
      setStep("type");
      setDisplayName("");
      setProvider(null);
      setProviderSettings({});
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
    setProviderSettings({});
    setStep("config");
  };

  const handleConfigNext = () => {
    const ed = configRef.current;
    if (ed?.validate && !ed.validate()) {
      return;
    }
    const state = ed ? ed.state : {};
    setProviderSettings(state);
    setError(null);

    if (provider === "_token" || provider === "_server") {
      setStep("connect");
      return;
    }

    setVerifying(true);
    checkRepoExists({ type: provider, config: state })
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

  const SelectedProvider = supportedProviders.find((p) => p.provider === provider)?.component;

  const title = { type: "Add a target", config: "Storage configuration", create: "Create new repository", connect: "Connect to repository" }[step];

  return (
    <Modal show={show} onHide={onClose}>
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
            <Field label="Display name" help="A real, meaningful name -- required, shown everywhere this target appears.">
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
                {supportedProviders.map((p) => (
                  <Button
                    key={p.provider}
                    variant={p.provider.startsWith("_") ? "secondary" : "outline-primary"}
                    size="sm"
                    className="me-2 mb-2"
                    onClick={() => chooseProvider(p.provider)}
                    data-testid={`add-target-provider-${p.provider}`}
                  >
                    {p.description}
                  </Button>
                ))}
              </div>
            </div>
          </>
        )}

        {step === "config" && SelectedProvider && <SelectedProvider ref={configRef} initial={providerSettings} />}

        {step === "create" && (
          <>
            <p>This storage doesn&apos;t have a repository yet. Choose a password to create one.</p>
            <Field label="Repository password" help="Used to encrypt the repository's contents.">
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
            <Button variant="outline-secondary" size="sm" onClick={() => setShowAdvanced((s) => !s)}>
              {showAdvanced ? "Hide" : "Show"} Advanced Options
            </Button>
            <Collapse in={showAdvanced}>
              <div className="mt-3">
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
                help="This storage already has a repository -- enter its password to connect."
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
          <>
            <Button variant="secondary" onClick={() => setStep("type")}>
              Back
            </Button>
            <Button variant="primary" onClick={handleConfigNext} disabled={verifying} data-testid="add-target-submit">
              {verifying ? "Checking…" : "Next"}
            </Button>
          </>
        )}
        {step === "create" && (
          <>
            <Button variant="secondary" onClick={() => setStep("config")}>
              Back
            </Button>
            <Button
              variant="primary"
              onClick={submitCreate}
              disabled={busy || !password || !confirmPassword}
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
              disabled={busy || (provider !== "_token" && !password)}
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
