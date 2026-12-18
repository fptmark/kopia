import { faFolderOpen } from "@fortawesome/free-solid-svg-icons";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import React, { useState } from "react";
import Button from "react-bootstrap/Button";
import Form from "react-bootstrap/Form";
import { errorMessage } from "../api";
import { createS3Bucket } from "../repos";
import { DirectoryBrowseButton } from "./DirectoryBrowser";
import { Field, NumberField, SwitchField } from "./Form";

function hasExactlyOneOf(values, names) {
  return names.filter((n) => values[n]).length === 1;
}

// Same field names and requiredness as the legacy single-repo wizard's own per-provider editors
// (src/components/SetupRepository*.jsx) -- this just lays them out in the single-column style used by the
// rest of this dialog instead of reusing those components' own dense Bootstrap grid. Each entry is a
// function of the provider's current values so a provider can show/hide fields conditionally (sftp's
// external-SSH toggle).
const PROVIDER_FIELDS = {
  filesystem: () => [{ name: "path", label: "Directory Path", required: true, type: "directory" }],
  gcs: () => [
    { name: "bucket", label: "GCS Bucket", required: true },
    { name: "prefix", label: "Object Name Prefix" },
    { name: "credentialsFile", label: "Credentials File" },
    { name: "credentials", label: "Credentials JSON", type: "textarea" },
  ],
  s3: () => [
    { name: "bucket", label: "Bucket", required: true },
    { name: "endpoint", label: "Server Endpoint", help: "Defaults to s3.amazonaws.com if left blank." },
    { name: "region", label: "Override Region" },
    { name: "doNotUseTLS", label: "Use HTTP connection (insecure)", type: "switch" },
    { name: "doNotVerifyTLS", label: "Do not verify TLS certificate", type: "switch" },
    { name: "accessKeyID", label: "Access Key ID", required: true },
    { name: "secretAccessKey", label: "Secret Access Key", required: true, type: "password" },
    { name: "sessionToken", label: "Session Token", type: "password" },
    { name: "prefix", label: "Object Name Prefix" },
  ],
  b2: () => [
    { name: "bucket", label: "B2 Bucket", required: true },
    { name: "keyId", label: "Key ID", required: true },
    { name: "key", label: "Key", required: true, type: "password" },
    { name: "prefix", label: "Object Name Prefix" },
  ],
  azureBlob: () => [
    { name: "container", label: "Container", required: true },
    { name: "storageAccount", label: "Storage Account", required: true },
    { name: "storageKey", label: "Access Key", type: "password" },
    { name: "sasToken", label: "SAS Token", type: "password" },
    {
      name: "storageDomain",
      label: "Azure Storage Domain",
      help: "Defaults to 'blob.core.windows.net' if left blank.",
    },
    { name: "prefix", label: "Object Name Prefix" },
  ],
  sftp: (v) => [
    { name: "host", label: "Host", required: true },
    { name: "username", label: "User", required: true },
    { name: "port", label: "Port", type: "number" },
    { name: "path", label: "Path", required: true },
    ...(!v.externalSSH
      ? [
          { name: "password", label: "Password", type: "password" },
          { name: "keyfile", label: "Path to key file" },
          {
            name: "keyData",
            label: "Key Data",
            type: "textarea",
            help: "One of Password, Key File or Key Data is required.",
          },
          { name: "knownHostsFile", label: "Path to known_hosts File" },
          {
            name: "knownHostsData",
            label: "Known Hosts Data",
            type: "textarea",
            help: "Either Known Hosts File or Known Hosts Data is required, but not both.",
          },
        ]
      : []),
    {
      name: "externalSSH",
      label: "Launch external password-less SSH command",
      type: "switch",
      help: "By default Kopia connects to the server using internal SSH client which supports limited options. Alternatively it may launch external password-less SSH command, which supports additional options, but is generally less efficient than the built-in client.",
    },
    ...(v.externalSSH
      ? [
          { name: "sshCommand", label: "SSH Command" },
          {
            name: "sshArguments",
            label: "SSH Arguments",
            help: "'user@host -s sftp' will be appended automatically.",
          },
        ]
      : []),
  ],
  rclone: () => [
    { name: "remotePath", label: "Rclone Remote Path", required: true, help: "<name-of-rclone-remote>:<path>" },
    { name: "rcloneExe", label: "Rclone Executable Path" },
  ],
  webdav: () => [
    { name: "url", label: "WebDAV Server URL", required: true, help: "http[s]://server:port/path" },
    { name: "username", label: "Username" },
    { name: "password", label: "Password", type: "password" },
  ],
  _server: () => [
    { name: "url", label: "Server address", required: true, help: "https://<host>:port" },
    { name: "serverCertFingerprint", label: "Trusted server certificate fingerprint (SHA256)" },
  ],
  _token: () => [{ name: "token", label: "Token", required: true, type: "password" }],
};

/** Non-empty starting values a provider needs before the user has touched anything (sftp's default port). */
export const PROVIDER_DEFAULTS = {
  sftp: { port: 22 },
};

function fieldsFor(provider, values) {
  return (PROVIDER_FIELDS[provider] || (() => []))(values);
}

/** Fills in a provider's own silent defaults for fields left blank (S3's endpoint defaults to AWS), and
 * strips leading/trailing whitespace from every text value -- a pasted key with a stray space or newline
 * looks identical to the real thing in the field, but fails auth in a way that's indistinguishable from a
 * wrong key. Runs right before values are validated or submitted, so the user sees exactly what will be
 * used rather than a value changing invisibly on the server. */
export function normalizeProviderSettings(provider, values) {
  const trimmed = Object.fromEntries(Object.entries(values).map(([k, v]) => [k, typeof v === "string" ? v.trim() : v]));

  if (provider === "s3" && !trimmed.endpoint) {
    trimmed.endpoint = "s3.amazonaws.com";
  }

  return trimmed;
}

// AWS access key IDs and secret keys are a fixed length -- catching a wrong length here, before any
// request goes out, turns a confusing round-trip through "does not exist in our records" (which looks
// identical whether the field is empty, truncated, or just stale from a browser autofill) into an
// immediate, specific, in-form error.
const AWS_KEY_LENGTHS = { accessKeyID: 20, secretAccessKey: 40 };

/** Returns a map of fieldName -> error message, empty if values are good enough to move on. */
export function validateProviderFields(provider, values) {
  const errors = {};

  for (const f of fieldsFor(provider, values)) {
    if (f.required && !values[f.name]) {
      errors[f.name] = "Required field";
    }
  }

  if (provider === "s3") {
    for (const [name, expected] of Object.entries(AWS_KEY_LENGTHS)) {
      const v = values[name];
      if (v && v.length !== expected) {
        errors[name] =
          `AWS ${name === "accessKeyID" ? "Access Key IDs" : "Secret Access Keys"} are ${expected} characters (this one is ${v.length}).`;
      }
    }
  }

  if (provider === "sftp" && !values.externalSSH) {
    if (!hasExactlyOneOf(values, ["password", "keyfile", "keyData"])) {
      errors.keyData = "One of Password, Key File or Key Data is required.";
    }
    if (!hasExactlyOneOf(values, ["knownHostsFile", "knownHostsData"])) {
      errors.knownHostsData = "Either Known Hosts File or Known Hosts Data is required, but not both.";
    }
  }

  return errors;
}

/** The fields for one storage provider, controlled by the caller's own values/onChange. */
export function ProviderConfigFields({ provider, values, onChange, errors }) {
  const set = (name, v) => onChange({ ...values, [name]: v });
  const [bucketStatus, setBucketStatus] = useState(null); // null | "creating" | "created" | { error }

  const handleCreateBucket = () => {
    const settings = normalizeProviderSettings("s3", values);
    const preflight = validateProviderFields("s3", settings);

    if (preflight.accessKeyID || preflight.secretAccessKey) {
      setBucketStatus({ error: preflight.accessKeyID || preflight.secretAccessKey });
      return;
    }

    setBucketStatus("creating");
    createS3Bucket(settings).then(
      () => setBucketStatus("created"),
      (e) => setBucketStatus({ error: errorMessage(e) }),
    );
  };

  return (
    <>
      {fieldsFor(provider, values).map((f) => {
        const testId = "add-target-field-" + f.name;

        if (f.type === "switch") {
          return (
            <SwitchField
              key={f.name}
              label={f.label}
              help={f.help}
              checked={!!values[f.name]}
              onChange={(v) => set(f.name, v)}
              data-testid={testId}
            />
          );
        }

        // Live character count for S3's access key fields -- a pasted value with a stray character or
        // one silently reverted by browser autofill looks identical to the real thing on screen, but a
        // visible count makes that discrepancy obvious without needing devtools.
        const expectedLen = AWS_KEY_LENGTHS[f.name];
        const help = expectedLen ? `${(values[f.name] || "").length} / ${expectedLen} characters` : f.help;

        return (
          <Field key={f.name} label={f.label} help={help} error={errors?.[f.name]} required={f.required}>
            {(id) => {
              if (f.type === "directory") {
                return (
                  <div className="nx-row">
                    <Form.Control
                      id={id}
                      value={values[f.name] || ""}
                      isInvalid={!!errors?.[f.name]}
                      onChange={(e) => set(f.name, e.target.value)}
                      data-testid={testId}
                    />
                    {window.kopiaUI ? (
                      <Button
                        variant="outline-secondary"
                        onClick={() => window.kopiaUI.selectDirectory((p) => set(f.name, p))}
                      >
                        <FontAwesomeIcon icon={faFolderOpen} />
                      </Button>
                    ) : (
                      <DirectoryBrowseButton path={values[f.name]} onSelect={(p) => set(f.name, p)} />
                    )}
                  </div>
                );
              }

              if (f.type === "number") {
                return (
                  <NumberField
                    id={id}
                    value={values[f.name] ?? ""}
                    isInvalid={!!errors?.[f.name]}
                    onChange={(n) => set(f.name, n)}
                    data-testid={testId}
                  />
                );
              }

              return (
                <Form.Control
                  id={id}
                  as={f.type === "textarea" ? "textarea" : undefined}
                  rows={f.type === "textarea" ? 5 : undefined}
                  type={f.type === "password" ? "password" : "text"}
                  value={values[f.name] ?? ""}
                  isInvalid={!!errors?.[f.name]}
                  onChange={(e) => set(f.name, e.target.value)}
                  data-testid={testId}
                />
              );
            }}
          </Field>
        );
      })}
      {provider === "s3" && (
        <div className="nx-row nx-field">
          <Button
            variant="outline-secondary"
            size="sm"
            disabled={bucketStatus === "creating" || !values.bucket || !values.accessKeyID || !values.secretAccessKey}
            onClick={handleCreateBucket}
            data-testid="add-target-create-bucket"
          >
            {bucketStatus === "creating" ? "Creating…" : "Create bucket"}
          </Button>
          {bucketStatus === "created" && <span className="text-success small">Bucket ready.</span>}
          {bucketStatus?.error && <span className="text-danger small">{bucketStatus.error}</span>}
        </div>
      )}
    </>
  );
}
