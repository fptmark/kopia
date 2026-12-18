import React from "react";
import { PAGE_SIZES } from "../../contexts/UIPreferencesContext";
import { DATE_FORMATS } from "../format";
import { Field, FormSection, NumberField, Panel, Select } from "../ui";

/**
 * How the pages look, how the Mac behaves while backing up, and how much checking each snapshot gets.
 * draft/change come from useSettingsDraft -- nothing here reaches the server until the page's Save is
 * clicked.
 */
export function Settings({ draft, change }) {
  const {
    theme,
    fontSize,
    bytesStringBase2,
    pageSize,
    keepAwake,
    dateFormat,
    wakeGraceMinutes,
    retryTierThresholdHours,
    oftenRetryCount,
    oftenRetryIntervalMinutes,
    occasionalRetryCount,
    occasionalRetryIntervalMinutes,
  } = draft;

  return (
    <Panel className="nx-panel-plain">
      <FormSection title="Appearance">
        <div className="row">
          <div className="col-md-6 col-lg-3">
            <Field label="Theme">
              {(id) => (
                <Select id={id} value={theme} onChange={(v) => change({ theme: v })}>
                  <option value="light">Light</option>
                  <option value="dark">Dark</option>
                </Select>
              )}
            </Field>
          </div>
          <div className="col-md-6 col-lg-3">
            <Field label="Text size">
              {(id) => (
                <Select id={id} value={fontSize} onChange={(v) => change({ fontSize: v })}>
                  <option value="fs-6">Small</option>
                  <option value="fs-5">Medium</option>
                  <option value="fs-4">Large</option>
                </Select>
              )}
            </Field>
          </div>
          <div className="col-md-6 col-lg-3">
            <Field label="Sizes are written in">
              {(id) => (
                <Select
                  id={id}
                  value={String(bytesStringBase2)}
                  onChange={(v) => change({ bytesStringBase2: v === "true" })}
                >
                  <option value="false">Base 10 (KB, MB, GB, TB)</option>
                  <option value="true">Base 2 (KiB, MiB, GiB, TiB)</option>
                </Select>
              )}
            </Field>
          </div>
          <div className="col-md-6 col-lg-3">
            <Field label="Rows per table page">
              {(id) => (
                <Select id={id} value={pageSize} onChange={(v) => change({ pageSize: Number(v) })}>
                  {PAGE_SIZES.map((n) => (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          </div>
          <div className="col-md-6 col-lg-3">
            <Field label="Dates in tables" help="Tables only.">
              {(id) => (
                <Select id={id} value={dateFormat} onChange={(v) => change({ dateFormat: v })}>
                  {DATE_FORMATS.map((f) => (
                    <option key={f.id} value={f.id}>
                      {f.label}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          </div>
        </div>
      </FormSection>
      <FormSection title="Power">
        <div className="row">
          <div className="col-lg-8">
            <Field
              label="Keep the Mac awake during snapshots and checks"
              help="Prevents sleep while a snapshot or check runs. Closing the lid on battery still sleeps."
            >
              {(id) => (
                <Select id={id} value={keepAwake} onChange={(v) => change({ keepAwake: v })}>
                  <option value="idle">Prevent idle sleep (any power source)</option>
                  <option value="ac">Also prevent lid-close sleep on AC power</option>
                </Select>
              )}
            </Field>
          </div>
          <div className="col-lg-8">
            <Field
              label="Treat a snapshot as stale for this long after waking from sleep"
              help="A real wake can leave the latest snapshot briefly looking overdue before scheduling has caught up. The health check waits this long after a start or a wake before flagging it."
            >
              {(id) => (
                <div className="nx-row">
                  <NumberField
                    id={id}
                    size="sm"
                    min={1}
                    max={60}
                    style={{ width: "6rem" }}
                    value={wakeGraceMinutes}
                    onChange={(n) => change({ wakeGraceMinutes: n })}
                  />
                  <span>minutes</span>
                </div>
              )}
            </Field>
          </div>
        </div>
      </FormSection>
      <FormSection title="Automatic retries">
        <div className="row">
          <div className="col-lg-8">
            <Field
              label={'A source is "often" scheduled if its own runs are this close together'}
              help="Applies to Snapshot and Verify. A source whose own schedule is within this many hours gets a short retry burst on failure; a less frequent source gets a longer one, and also won't start a fresh automatic run sooner than this many hours after its last one completed."
            >
              {(id) => (
                <div className="nx-row">
                  <NumberField
                    id={id}
                    size="sm"
                    min={1}
                    max={24}
                    style={{ width: "6rem" }}
                    value={retryTierThresholdHours}
                    onChange={(n) => change({ retryTierThresholdHours: n })}
                  />
                  <span>hours</span>
                </div>
              )}
            </Field>
          </div>
        </div>
        <div className="row">
          <div className="col-lg-8">
            <Field
              label="Often: retry this many times, this far apart"
              help="Every failed automatic attempt gets this burst first, regardless of tier."
            >
              {(id) => (
                <div className="nx-row">
                  <NumberField
                    id={id}
                    size="sm"
                    min={0}
                    max={20}
                    style={{ width: "5rem" }}
                    value={oftenRetryCount}
                    onChange={(n) => change({ oftenRetryCount: n })}
                  />
                  <span>times,</span>
                  <NumberField
                    id={`${id}-interval`}
                    size="sm"
                    min={1}
                    max={60}
                    style={{ width: "5rem" }}
                    value={oftenRetryIntervalMinutes}
                    onChange={(n) => change({ oftenRetryIntervalMinutes: n })}
                  />
                  <span>minutes apart</span>
                </div>
              )}
            </Field>
          </div>
        </div>
        <div className="row">
          <div className="col-lg-8">
            <Field
              label="Occasional: then escalate to this many more, this far apart"
              help="Only for a source whose own schedule is less frequent than the threshold above, once the often burst is also exhausted."
            >
              {(id) => (
                <div className="nx-row">
                  <NumberField
                    id={id}
                    size="sm"
                    min={0}
                    max={20}
                    style={{ width: "5rem" }}
                    value={occasionalRetryCount}
                    onChange={(n) => change({ occasionalRetryCount: n })}
                  />
                  <span>times,</span>
                  <NumberField
                    id={`${id}-interval`}
                    size="sm"
                    min={1}
                    max={120}
                    style={{ width: "5rem" }}
                    value={occasionalRetryIntervalMinutes}
                    onChange={(n) => change({ occasionalRetryIntervalMinutes: n })}
                  />
                  <span>minutes apart</span>
                </div>
              )}
            </Field>
          </div>
        </div>
      </FormSection>
    </Panel>
  );
}
