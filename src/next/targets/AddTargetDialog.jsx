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
import OverlayTrigger from "react-bootstrap/OverlayTrigger";
import Tooltip from "react-bootstrap/Tooltip";
import { supportedProviders } from "../../components/SetupRepository";
import { useNavigate } from "react-router";
import { useAction, useLoad, useNotice } from "../hooks";
import { applyTemplateChoices, EditAfter, TemplateChoices } from "../policy/TemplateChoices";
import { checkRepoExists, createTarget, loadRepos, repoAlgorithms } from "../repos";
import { listTemplates, templateURL } from "../templates";
import {
  PROVIDER_DEFAULTS,
  ProviderConfigFields,
  normalizeProviderSettings,
  validateProviderFields,
} from "../ui/ProviderConfigFields";
import { Dialog, Field, Loaded, Notice, NoticeBar, Select, TextInput } from "../ui";
import { TIP_DELAY } from "../ui/Verification";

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
  rclone:
    "Delegates to an already-configured rclone remote, giving access to anything rclone supports (Dropbox, OneDrive, and dozens more).",
  webdav: "Connects over the WebDAV protocol -- common on NAS devices and some cloud storage. Needs its own login.",
  _server:
    "Connects to another Kopia server acting as a gateway, instead of talking to storage directly -- useful for giving this client access without handing it real storage credentials.",
  _token:
    "Paste a connection token (from `kopia repository status --show-connection-token`) instead of re-entering storage details and a password by hand.",
};

/**
 * Add a target: pick a display name and a storage type, fill in that type's own fields (reusing the
 * same per-provider editors the first-run repository wizard uses), then either create a brand-new
 * repository there or connect to one that already exists -- registered and connected under a
 * server-generated id. There is no "id" field anywhere in this dialog: it's an internal detail the
 * server picks, never something a person should have to invent.
 */
export function AddTargetDialog({ show, onClose, onAdded }) {
  const [step, setStep] = useState("type"); // "type" | "config" | "create" | "connect" | "template"
  const navigate = useNavigate();
  const [createdId, setCreatedId] = useState("");
  const [choices, setChoices] = useState({});
  const [editAfter, setEditAfter] = useState(false);
  const repos = useLoad(loadRepos, [], { enabled: show && step === "template" });
  const templates = useLoad(listTemplates, [], { enabled: show && step === "template" });
  const [displayName, setDisplayName] = useState("");
  const [provider, setProvider] = useState(null);
  const [providerSettings, setProviderSettings] = useState({});
  const [configErrors, setConfigErrors] = useState({});
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const notice = useNotice();
  const { busy, run: submitRun } = useAction(notice);
  const { busy: verifying, run: verifyRun } = useAction(notice);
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
      setCreatedId("");
      setChoices({});
      setEditAfter(false);
      setDisplayName("");
      setProvider(null);
      setProviderSettings({});
      setConfigErrors({});
      setPassword("");
      setConfirmPassword("");
      notice.clear();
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
      notice.error("Enter a display name first.");
      return;
    }
    notice.clear();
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
    notice.clear();

    if (provider === "_token" || provider === "_server") {
      setStep("connect");
      return;
    }

    verifyRun(() => checkRepoExists({ type: provider, config: settings }), {
      fail: "",
      then: (exists) => setStep(exists ? "connect" : "create"),
    });
  };

  const submit = (req) => {
    notice.clear();
    submitRun(() => createTarget({ displayName, clientOptions: { description: displayName }, ...req }), {
      fail: "",
      then: (target) => {
        // the target exists now; its template is the last, optional, step
        setCreatedId(target.id);
        setStep("template");
        onAdded();
      },
    });
  };

  const candidates = createdId ? [{ level: "target", key: createdId }] : [];
  const usesTemplate = candidates.length > 0 && (choices["target:" + createdId]?.use ?? true);

  const finishTemplate = () =>
    submitRun(() => applyTemplateChoices(candidates, templates.data, choices), {
      fail: "Template not created",
      then: () => {
        onClose();
        if (editAfter && usesTemplate) {
          navigate(templateURL("target", createdId));
        }
      },
    });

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
      notice.error("Passwords don't match.");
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

  const title = {
    type: "Add a target",
    config: "Storage configuration",
    create: "Create new repository",
    connect: "Connect to repository",
    template: "Target template for " + displayName,
  }[step];

  return (
    <Dialog
      title={<>{title}</>}
      footer={
        <>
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
              <Button variant="primary" onClick={submitCreate} disabled={busy} data-testid="add-target-submit">
                {busy ? "Creating…" : "Create Target"}
              </Button>
            </>
          )}
          {step === "template" && (
            <Loaded state={templates}>
              {(existing) => (
                <>
                  <p className="nx-muted">
                    {displayName} is added. A target template holds the settings and rules shared by every source backed
                    up to it.
                  </p>
                  <TemplateChoices
                    candidates={candidates}
                    existing={existing}
                    repos={repos.data ?? []}
                    value={choices}
                    onChange={setChoices}
                  />
                  <EditAfter
                    what="template"
                    checked={editAfter && usesTemplate}
                    disabled={!usesTemplate}
                    onChange={setEditAfter}
                  />
                </>
              )}
            </Loaded>
          )}

          {step === "connect" && (
            <>
              <Button
                variant="secondary"
                onClick={() => setStep(provider === "_token" || provider === "_server" ? "type" : "config")}
              >
                Back
              </Button>
              <Button variant="primary" onClick={submitConnect} disabled={busy} data-testid="add-target-submit">
                {busy ? "Adding…" : "Add Target"}
              </Button>
            </>
          )}
          {step === "template" && (
            <>
              <Button variant="secondary" onClick={onClose} disabled={busy}>
                Skip
              </Button>
              <Button
                variant="primary"
                onClick={finishTemplate}
                disabled={busy || !templates.data || !repos.data}
                data-testid="add-target-template-done"
              >
                {busy ? "Saving…" : "Done"}
              </Button>
            </>
          )}
        </>
      }
      show={show}
      onClose={onClose}
      size="lg"
      backdrop="static"
      keyboard={false}
    >
      <NoticeBar notice={notice} />

      {step === "type" && (
        <>
          <Field label="Display name" required help="A real, meaningful name, shown everywhere this target appears.">
            {(id) => (
              <TextInput
                id={id}
                autoFocus
                value={displayName}
                onChange={(v) => setDisplayName(v)}
                data-testid="add-target-display-name"
              />
            )}
          </Field>
          <Field label="Storage type">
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
                  <OverlayTrigger key={p.provider} placement="top" delay={TIP_DELAY} overlay={<Tooltip>{tip}</Tooltip>}>
                    {button}
                  </OverlayTrigger>
                );
              })}
            </div>
          </Field>
        </>
      )}

      {step === "config" && (
        <ProviderConfigFields
          provider={provider}
          values={providerSettings}
          onChange={setProviderSettings}
          errors={configErrors}
        />
      )}

      {step === "create" && (
        <>
          <p>This storage doesn&apos;t have a repository yet. Choose a password to create one.</p>
          <Field
            label="Repository password"
            help="Used to encrypt the repository's contents. Optional -- leave blank to skip password protection."
          >
            {(id) => (
              <TextInput
                id={id}
                autoFocus
                type="password"
                value={password}
                onChange={(v) => setPassword(v)}
                data-testid="add-target-password"
              />
            )}
          </Field>
          <Field label="Confirm password">
            {(id) => (
              <TextInput
                id={id}
                type="password"
                value={confirmPassword}
                onChange={(v) => setConfirmPassword(v)}
                data-testid="add-target-confirm-password"
              />
            )}
          </Field>
          {!password && (
            <Notice kind="warning">
              No password set -- anyone with access to this storage can read its contents. Only skip this for throwaway
              or already-otherwise-secured targets.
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
                      <Select id={id} value={hash} onChange={(v) => setHash(v)}>
                        {algorithms.data.hash.map((a) => (
                          <option key={a.id} value={a.id}>
                            {a.id}
                          </option>
                        ))}
                      </Select>
                    )}
                  </Field>
                  <Field label="Encryption algorithm">
                    {(id) => (
                      <Select id={id} value={encryption} onChange={(v) => setEncryption(v)}>
                        {algorithms.data.encryption.map((a) => (
                          <option key={a.id} value={a.id}>
                            {a.id}
                          </option>
                        ))}
                      </Select>
                    )}
                  </Field>
                  <Field label="Splitter">
                    {(id) => (
                      <Select id={id} value={splitter} onChange={(v) => setSplitter(v)}>
                        {algorithms.data.splitter.map((a) => (
                          <option key={a.id} value={a.id}>
                            {a.id}
                          </option>
                        ))}
                      </Select>
                    )}
                  </Field>
                  <Field label="Repository format">
                    {(id) => (
                      <Select id={id} value={formatVersion} onChange={(v) => setFormatVersion(v)}>
                        <option value="2">Latest format</option>
                        <option value="1">Legacy format compatible with v0.8</option>
                      </Select>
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
                <TextInput
                  id={id}
                  autoFocus
                  type="password"
                  value={password}
                  onChange={(v) => setPassword(v)}
                  data-testid="add-target-password"
                />
              )}
            </Field>
          )}
        </>
      )}
    </Dialog>
  );
}
