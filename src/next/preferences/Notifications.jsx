import React, { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import Button from "react-bootstrap/Button";
import Dropdown from "react-bootstrap/Dropdown";
import Form from "react-bootstrap/Form";
import { DurationInput } from "../../components/DurationInput";
import { WhenField } from "../../components/WhenField";
import { errorMessage } from "../api";
import { useLoad } from "../hooks";
import {
  DEFAULT_DIGEST,
  DIGEST,
  EVENT_NAME,
  failuresLabel,
  FAILURES,
  isScheduled,
  loadDestinations,
  loadNotificationLog,
  MAX_REPEAT_SECONDS,
  MIN_REPEAT_SECONDS,
  newDestination,
  saveDestinations,
  SMTP_TEST_DESTINATION_ID,
  testDestination,
  testSMTP,
  TYPES,
} from "../notifications";
import { ConfirmDialog, DataTable, DateTimeText, Field, FormSection, Loaded, NumberField, Panel, StatusBadge } from "../ui";

/** A drop-down of check boxes: which failures this destination is told about. */
function FailuresPicker({ d, onChange }) {
  const has = (id) => d.failures?.includes(id);
  const toggle = (id) => onChange(has(id) ? d.failures.filter((x) => x !== id) : [...(d.failures || []), id]);

  return (
    <Dropdown autoClose="outside">
      <Dropdown.Toggle size="sm" variant="secondary" className="w-100 text-start" aria-label={`Failures for ${d.name}`}>
        {failuresLabel(d)}
      </Dropdown.Toggle>
      {/* Portaled to <body> -- the table this sits in scrolls horizontally (.nx-table-scroll, overflow-x:
          auto) inside a rounded card that clips overflow (.nx-table-wrap, overflow: hidden), so the menu's
          normal in-place DOM position gets cut off. (popperConfig={{strategy:"fixed"}} alone doesn't fix
          this: it computes a wrong offset in this nesting, landing the menu near the page's top-left corner
          instead of under the toggle -- a portal sidesteps that by not nesting it under the clipping
          ancestors at all, and Popper's default "absolute" positioning works fine once it isn't.) */}
      {createPortal(
        <Dropdown.Menu className="nx-failures-menu" style={{ minWidth: "19rem" }}>
          {FAILURES.map((f) => (
            <Form.Check
              key={f.id}
              type="checkbox"
              id={`${d.id}-failure-${f.id}`}
              label={f.name}
              checked={!!has(f.id)}
              onChange={() => toggle(f.id)}
            />
          ))}
        </Dropdown.Menu>,
        document.body,
      )}
    </Dropdown>
  );
}

function WhenCell({ d, onChange }) {
  const s = d.digest || DEFAULT_DIGEST;
  if (!isScheduled(d)) {
    return <span className="nx-muted">{"—"}</span>;
  }
  return (
    <WhenField
      name={d.name}
      freq={s.freq}
      weekday={s.weekday ?? 0}
      dom={s.dom ?? 1}
      time={s.time}
      onChange={(patch) => onChange({ ...d, digest: { ...s, ...patch } })}
    />
  );
}

function RecentMessages({ dests }) {
  const log = useLoad(loadNotificationLog, [], { refreshMs: 30000 });
  const nameOf = (id) =>
    dests.find((d) => d.id === id)?.name || (id === SMTP_TEST_DESTINATION_ID ? "Email server" : id);

  return (
    <Panel title="Recent messages" flush data-testid="recent-messages">
      <DataTable
        label="recent messages"
        data={log.data ?? []}
        getRowId={(l) => `${l.sentAt}-${l.destination}-${l.event}`}
        footer={false}
        emptyText="Nothing has been sent yet."
        columns={[
          { id: "when", header: "When", cell: (l) => <DateTimeText value={l.sentAt} /> },
          { id: "to", header: "Destination", cell: (l) => nameOf(l.destination) },
          { id: "what", header: "Message", cell: (l) => EVENT_NAME[l.event] || l.event },
          {
            id: "result",
            header: "Result",
            cell: (l) =>
              l.status === "sent" ? (
                <StatusBadge kind="ok">Sent</StatusBadge>
              ) : (
                <>
                  <StatusBadge kind="error">Failed</StatusBadge> <span className="small text-break">{l.error}</span>
                </>
              ),
          },
          {
            id: "tries",
            header: "",
            cell: (l) => (l.attempts > 1 ? <span className="nx-muted small">{l.attempts} tries</span> : ""),
          },
        ]}
      />
    </Panel>
  );
}

/** Where backup alerts go: one row per destination, then the recent messages. */
export function Notifications() {
  const state = useLoad(loadDestinations, []);
  const [dests, setDests] = useState(null);
  const [repeat, setRepeat] = useState(null);
  const [smtp, setSmtp] = useState(null);
  const [status, setStatus] = useState({ kind: "", text: "" });
  const [removing, setRemoving] = useState(null);
  const latestRef = useRef([]);
  const repeatRef = useRef(0);
  const smtpRef = useRef(null);
  const seqRef = useRef(0);

  // the saved list seeds what is edited here; edits are shown at once and saved in the background
  useEffect(() => {
    if (state.data) {
      latestRef.current = state.data.destinations;
      repeatRef.current = state.data.repeatSeconds;
      smtpRef.current = state.data.smtp;
      setDests(state.data.destinations);
      setRepeat(state.data.repeatSeconds);
      setSmtp(state.data.smtp);
    }
  }, [state.data]);

  const persist = useCallback((list) => {
    const n = ++seqRef.current;
    return saveDestinations(repeatRef.current, list, smtpRef.current).then(
      () => n === seqRef.current && setStatus({ kind: "ok", text: "Saved." }),
      (e) => n === seqRef.current && setStatus({ kind: "error", text: "Not saved: " + errorMessage(e) }),
    );
  }, []);

  // text fields are saved when left, not on every keystroke
  const change = (list, save = true) => {
    latestRef.current = list;
    setDests(list);
    if (save) {
      persist(list);
    }
  };
  const replace = (d, save) =>
    change(
      latestRef.current.map((x) => (x.id === d.id ? d : x)),
      save,
    );

  const changeSmtp = (patch, save = false) => {
    const next = { ...smtpRef.current, ...patch };
    smtpRef.current = next;
    setSmtp(next);
    if (save) {
      persist(latestRef.current);
    }
  };

  const test = (d) => {
    setStatus({ kind: "", text: `Sending a test message to ${d.name}...` });
    return testDestination(d.id).then(
      () => setStatus({ kind: "ok", text: `Test message sent to ${d.name}.` }),
      (e) => setStatus({ kind: "error", text: `Test to ${d.name} failed: ${errorMessage(e)}` }),
    );
  };

  const testSmtpServer = () => {
    setStatus({ kind: "", text: "Sending a test message to the server's From address..." });
    return testSMTP().then(
      () => setStatus({ kind: "ok", text: "Test message sent." }),
      (e) => setStatus({ kind: "error", text: "SMTP test failed: " + errorMessage(e) }),
    );
  };

  // Shown in both panels below -- one save model (every field here applies the moment you leave it, same as
  // the Destinations table above it), so the confirmation needs to be visible wherever you're actually
  // looking, not just next to "Add destination".
  const statusLine = status.text && (
    <span className={"small " + (status.kind === "error" ? "text-danger" : "nx-muted")} role="status">
      {status.text}
    </span>
  );

  return (
    <Loaded state={state}>
      {() =>
        !dests ? null : (
          <>
            <Panel
              title="Destinations"
              flush
              data-testid="notification-destinations"
              actions={
                <>
                  {statusLine}
                  <Dropdown align="end">
                    <Dropdown.Toggle variant="primary" size="sm">
                      Add destination
                    </Dropdown.Toggle>
                    <Dropdown.Menu>
                      {Object.entries(TYPES).map(([type, t]) => (
                        <Dropdown.Item key={type} onClick={() => change([...latestRef.current, newDestination(type)])}>
                          {t.menu}
                        </Dropdown.Item>
                      ))}
                    </Dropdown.Menu>
                  </Dropdown>
                </>
              }
            >
              <DataTable
                label="destinations"
                data={dests}
                getRowId={(d) => d.id}
                footer={false}
                emptyText="No destinations."
                columns={[
                  {
                    id: "name",
                    header: "Destination",
                    cell: (d) => <span className="fw-semibold">{d.name}</span>,
                  },
                  {
                    id: "address",
                    header: "Address",
                    cell: (d) => (
                      <>
                        {TYPES[d.type]?.field && (
                          <Form.Control
                            size="sm"
                            aria-label={`Send to for ${d.name}`}
                            placeholder={TYPES[d.type].field}
                            value={d.target || ""}
                            onChange={(e) => replace({ ...d, target: e.target.value }, false)}
                            onBlur={() => persist(latestRef.current)}
                          />
                        )}
                        {d.type === "email" && (
                          <Form.Control
                            size="sm"
                            aria-label={`Send from for ${d.name}`}
                            placeholder="From: the server's address"
                            value={d.from || ""}
                            onChange={(e) => replace({ ...d, from: e.target.value }, false)}
                            onBlur={() => persist(latestRef.current)}
                          />
                        )}
                      </>
                    ),
                  },
                  {
                    id: "failures",
                    header: "Immediate errors",
                    cell: (d) => <FailuresPicker d={d} onChange={(failures) => replace({ ...d, failures })} />,
                  },
                  {
                    id: "notifyOnSuccess",
                    header: "Immediate success",
                    cell: (d) => (
                      <Form.Check
                        type="checkbox"
                        id={`${d.id}-notify-success`}
                        label="Every snapshot"
                        aria-label={`Immediate success for ${d.name}`}
                        checked={!!d.notifyOnSuccess}
                        onChange={(e) => replace({ ...d, notifyOnSuccess: e.target.checked })}
                      />
                    ),
                  },
                  {
                    id: "digest",
                    header: () => (
                      <span title="Always a rollup of every success and failure since the last one, whatever Immediate errors and Immediate success are set to.">
                        Periodic digest
                      </span>
                    ),
                    cell: (d) => (
                      <Form.Select
                        size="sm"
                        aria-label={`Periodic digest for ${d.name}`}
                        value={d.digest?.freq || "off"}
                        onChange={(e) =>
                          replace({ ...d, digest: { ...DEFAULT_DIGEST, ...d.digest, freq: e.target.value } })
                        }
                      >
                        {DIGEST.map((s) => (
                          <option key={s.id} value={s.id}>
                            {s.name}
                          </option>
                        ))}
                      </Form.Select>
                    ),
                  },
                  { id: "when", header: "When", cell: (d) => <WhenCell d={d} onChange={(x) => replace(x)} /> },
                  {
                    id: "actions",
                    header: "",
                    align: "end",
                    cell: (d) => (
                      <span className="nx-inline">
                        <Button size="sm" variant="secondary" onClick={() => test(d)} aria-label={`Test ${d.name}`}>
                          Test
                        </Button>
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => setRemoving(d)}
                          aria-label={`Delete ${d.name}`}
                        >
                          Delete
                        </Button>
                      </span>
                    ),
                  },
                ]}
              />
            </Panel>

            <Panel
              title="Email server"
              flush
              data-testid="smtp-settings"
              actions={
                <>
                  {statusLine}
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={testSmtpServer}
                    disabled={!smtp.server}
                    aria-label="Test the email server"
                  >
                    Test
                  </Button>
                </>
              }
            >
              <FormSection>
                <div className="row">
                  <div className="col-md-6 col-lg-3">
                    <Field label="SMTP server">
                      {(id) => (
                        <Form.Control
                          id={id}
                          size="sm"
                          placeholder="smtp.example.com"
                          value={smtp.server || ""}
                          onChange={(e) => changeSmtp({ server: e.target.value })}
                          onBlur={() => persist(latestRef.current)}
                        />
                      )}
                    </Field>
                  </div>
                  <div className="col-md-6 col-lg-2">
                    <Field label="Port">
                      {(id) => (
                        <NumberField
                          id={id}
                          size="sm"
                          min={1}
                          max={65535}
                          value={smtp.port || 587}
                          onChange={(n) => changeSmtp({ port: n })}
                          onBlur={() => persist(latestRef.current)}
                        />
                      )}
                    </Field>
                  </div>
                  <div className="col-md-6 col-lg-3">
                    <Field label="Username" help="Leave blank if the server needs no authentication.">
                      {(id) => (
                        <Form.Control
                          id={id}
                          size="sm"
                          value={smtp.username || ""}
                          onChange={(e) => changeSmtp({ username: e.target.value })}
                          onBlur={() => persist(latestRef.current)}
                        />
                      )}
                    </Field>
                  </div>
                  <div className="col-md-6 col-lg-2">
                    <Field label="Password">
                      {(id) => (
                        <Form.Control
                          id={id}
                          type="password"
                          size="sm"
                          value={smtp.password || ""}
                          onChange={(e) => changeSmtp({ password: e.target.value })}
                          onBlur={() => persist(latestRef.current)}
                        />
                      )}
                    </Field>
                  </div>
                  <div className="col-md-6 col-lg-2">
                    <Field label="From address">
                      {(id) => (
                        <Form.Control
                          id={id}
                          size="sm"
                          placeholder="backups@example.com"
                          value={smtp.from || ""}
                          onChange={(e) => changeSmtp({ from: e.target.value })}
                          onBlur={() => persist(latestRef.current)}
                        />
                      )}
                    </Field>
                  </div>
                </div>
              </FormSection>
            </Panel>

            <div className="nx-row nx-muted small">
              Repeated failures are sent once every
              <DurationInput
                ariaLabel="Repeat period"
                seconds={repeat}
                minSeconds={MIN_REPEAT_SECONDS}
                maxSeconds={MAX_REPEAT_SECONDS}
                invalidMessage="Enter a number and a unit, from 1 min to 30 days."
                onCommit={(s) => {
                  repeatRef.current = s;
                  setRepeat(s);
                  persist(latestRef.current);
                }}
              />
              per destination.
            </div>

            <RecentMessages dests={dests} />

            <ConfirmDialog
              show={!!removing}
              title="Delete this destination?"
              confirmLabel="Delete"
              danger
              onCancel={() => setRemoving(null)}
              onConfirm={() => {
                change(latestRef.current.filter((x) => x.id !== removing.id));
                setRemoving(null);
              }}
            >
              {removing && <>"{removing.name}" stops receiving alerts.</>}
            </ConfirmDialog>
          </>
        )
      }
    </Loaded>
  );
}
