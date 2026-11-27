package notifyhub

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/atomicfile"
)

// Destination types.
const (
	TypeIMessage = "imessage"
	TypeMac      = "mac"
	TypeEmail    = "email" // sent over SMTP, configured in Settings.SMTP
)

// IMessageDestinationID is the id of the destination created from the iMessage recipient preference.
const IMessageDestinationID = "iphone"

// How often a destination gets a periodic digest (also used by Summary.Freq and Period, summary.go).
const (
	FreqOff     = "off"
	FreqDaily   = "daily"
	FreqWeekly  = "weekly"
	FreqMonthly = "monthly"
)

// Digest says whether and when a destination gets a periodic rollup covering every success and every
// failure since the last one -- never successes alone, see RenderSummary. Daily, weekly and monthly send one
// at Time (24-hour "HH:MM"), on Weekday (0 is Monday) or DOM (1-28, or 0 for the last day). It is independent
// of NotifyOnSuccess and of Failures: a destination can combine any of the three freely, e.g. an immediate
// ping on every success plus a separate weekly digest, which one Freq value covering both could not express.
type Digest struct {
	Freq    string `json:"freq"`
	Weekday int    `json:"weekday,omitempty"`
	DOM     int    `json:"dom,omitempty"`
	Time    string `json:"time,omitempty"`
}

// Scheduled reports whether the destination gets a periodic digest.
func (s Digest) Scheduled() bool {
	return s.Freq == FreqDaily || s.Freq == FreqWeekly || s.Freq == FreqMonthly
}

// Destination is one place notifications go. Failures it hears about, and a completed snapshot when
// NotifyOnSuccess is set, are always sent immediately; Digest is a separate periodic rollup.
type Destination struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Name   string `json:"name"`
	Target string `json:"target,omitempty"`
	// From overrides Settings.SMTP.From for this destination only; empty uses the configured SMTP From address.
	From     string    `json:"from,omitempty"`
	Failures []EventID `json:"failures"`
	// NotifyOnSuccess sends a message immediately whenever a snapshot completes.
	NotifyOnSuccess bool   `json:"notifyOnSuccess"`
	Digest          Digest `json:"digest"`
}

// HearsFailure reports whether the destination is told about this failure type.
func (d Destination) HearsFailure(id EventID) bool {
	for _, f := range d.Failures {
		if f == id {
			return true
		}
	}

	return false
}

// DefaultDigestTime is the time of day a new periodic digest is sent.
const DefaultDigestTime = "08:00"

func knownFailure(id EventID) bool {
	for _, f := range FailureEvents {
		if f == id {
			return true
		}
	}

	return false
}

// Validate rejects a list that could not be used.
func Validate(ds []Destination) error {
	seen := map[string]bool{}

	for _, d := range ds {
		if d.ID == "" || seen[d.ID] {
			return errors.Errorf("destination id %q is empty or used twice", d.ID)
		}

		seen[d.ID] = true

		if d.Type != TypeIMessage && d.Type != TypeMac && d.Type != TypeEmail {
			return errors.Errorf("destination %q has unknown type %q", d.ID, d.Type)
		}

		if d.Type == TypeEmail && !strings.Contains(strings.TrimSpace(d.Target), "@") {
			return errors.Errorf("destination %q needs an email address", d.ID)
		}

		if d.Type == TypeIMessage && strings.TrimSpace(d.Target) == "" {
			return errors.Errorf("destination %q needs a phone number or Apple ID", d.ID)
		}

		for _, f := range d.Failures {
			if !knownFailure(f) {
				return errors.Errorf("destination %q: unknown failure type %q", d.ID, f)
			}
		}

		if err := validateDigest(d.ID, d.Digest); err != nil {
			return err
		}
	}

	return nil
}

func validateDigest(id string, s Digest) error {
	switch s.Freq {
	case FreqOff:
		return nil
	case FreqDaily, FreqWeekly, FreqMonthly:
	default:
		return errors.Errorf("destination %q: digest setting %q is not off, daily, weekly or monthly", id, s.Freq)
	}

	if _, err := time.Parse("15:04", s.Time); err != nil {
		return errors.Errorf("destination %q: digest time %q is not HH:MM", id, s.Time)
	}

	if s.Weekday < 0 || s.Weekday > 6 || s.DOM < 0 || s.DOM > 28 {
		return errors.Errorf("destination %q: digest day is out of range", id)
	}

	return nil
}

// How long a failure that goes on is held back before it is sent again to the same destination, in seconds.
const (
	DefaultRepeatSeconds = 12 * 3600
	MinRepeatSeconds     = 60
	MaxRepeatSeconds     = 30 * 24 * 3600
)

type file struct {
	RepeatSeconds int           `json:"repeatSeconds,omitempty"`
	SMTP          SMTPSettings  `json:"smtp,omitempty"`
	Destinations  []Destination `json:"destinations"`
}

// Settings is the whole destinations file: the destinations, the SMTP server email destinations send
// through, and how many seconds a repeated failure is held back between messages to the same destination.
type Settings struct {
	RepeatSeconds int           `json:"repeatSeconds"`
	SMTP          SMTPSettings  `json:"smtp"`
	Destinations  []Destination `json:"destinations"`
}

// ValidateSettings rejects settings that could not be used. It does not require SMTP to be configured just
// because an email destination exists: that would block saving an unrelated change (another destination's
// own edit) on account of shared infrastructure nothing is asking to use yet. An email destination with no
// SMTP server configured fails instead where it is used -- Test and real sends -- with a clear message
// (smtpEmailProvider.Send).
func ValidateSettings(s Settings) error {
	if s.RepeatSeconds < MinRepeatSeconds || s.RepeatSeconds > MaxRepeatSeconds {
		return errors.New("the repeat period must be between 1 minute and 30 days")
	}

	return Validate(s.Destinations)
}

// legacyDestination reads either of the two earlier file formats: the first (a mode per event and one
// roll-up schedule) or the second (today's Failures plus one Success.Freq covering both "immediately, every
// snapshot" and the periodic cadence, which NotifyOnSuccess and Digest now express as two independent
// fields instead).
type legacyDestination struct {
	Destination
	Events map[EventID]string `json:"events"`
	Rollup *struct {
		Freq    string `json:"freq"`
		Weekday int    `json:"weekday"`
		DOM     int    `json:"dom"`
		Time    string `json:"time"`
	} `json:"rollup"`
	// OldSuccess is the second format's shape -- present only in a file saved before NotifyOnSuccess/Digest.
	OldSuccess *struct {
		Freq    string `json:"freq"`
		Weekday int    `json:"weekday"`
		DOM     int    `json:"dom"`
		Time    string `json:"time"`
	} `json:"success"`
}

// upgrade turns a destination from the first file format into the current one: every event that was on
// (immediately or in a roll-up) becomes a failure type, and a roll-up schedule becomes the digest.
func (l legacyDestination) upgrade() Destination {
	d := l.Destination
	d.Failures = []EventID{}
	d.Digest = Digest{Freq: FreqOff}

	rolled := false

	for _, id := range FailureEvents {
		switch l.Events[id] {
		case "now":
			d.Failures = append(d.Failures, id)
		case "roll":
			d.Failures = append(d.Failures, id)
			rolled = true
		}
	}

	switch {
	case l.Events["done"] == "now":
		d.NotifyOnSuccess = true
	case (rolled || l.Events["done"] == "roll") && l.Rollup != nil:
		d.Digest = Digest{Freq: l.Rollup.Freq, Weekday: l.Rollup.Weekday, DOM: l.Rollup.DOM, Time: l.Rollup.Time}
	}

	return d
}

// upgradeSuccess turns a destination from the second file format into the current one: "now" becomes
// NotifyOnSuccess, any other frequency becomes Digest.
func (l legacyDestination) upgradeSuccess() Destination {
	d := l.Destination
	if d.Failures == nil {
		d.Failures = []EventID{}
	}

	s := l.OldSuccess
	if s.Freq == "now" {
		d.NotifyOnSuccess = true
		d.Digest = Digest{Freq: FreqOff}
	} else {
		freq := s.Freq
		if freq == "" {
			freq = FreqOff
		}

		d.Digest = Digest{Freq: freq, Weekday: s.Weekday, DOM: s.DOM, Time: s.Time}
	}

	return d
}

func load(path string) (set Settings, upgraded bool, err error) {
	set.RepeatSeconds = DefaultRepeatSeconds

	b, err := os.ReadFile(path) //nolint:gosec
	if os.IsNotExist(err) {
		return set, false, nil
	}

	if err != nil {
		return set, false, errors.Wrap(err, "unable to read notification destinations")
	}

	var raw struct {
		RepeatSeconds int                 `json:"repeatSeconds"`
		RepeatHours   int                 `json:"repeatHours"` // the format before the period had units
		SMTP          SMTPSettings        `json:"smtp"`
		Destinations  []legacyDestination `json:"destinations"`
	}

	if err := json.Unmarshal(b, &raw); err != nil {
		return set, false, errors.Wrap(err, "notification destinations file is not valid JSON")
	}

	switch {
	case raw.RepeatSeconds > 0:
		set.RepeatSeconds = raw.RepeatSeconds
	case raw.RepeatHours > 0:
		set.RepeatSeconds = raw.RepeatHours * 3600
	}

	set.SMTP = raw.SMTP

	var ds []Destination

	for _, l := range raw.Destinations {
		switch {
		case l.Events != nil && l.Failures == nil && l.OldSuccess == nil && l.Digest.Freq == "":
			ds = append(ds, l.upgrade())
			upgraded = true
		case l.OldSuccess != nil:
			ds = append(ds, l.upgradeSuccess())
			upgraded = true
		default:
			d := l.Destination
			if d.Failures == nil {
				d.Failures = []EventID{}
			}

			if d.Digest.Freq == "" {
				d.Digest.Freq = FreqOff
			}

			ds = append(ds, d)
		}
	}

	set.Destinations = ds

	return set, upgraded, nil
}

// LoadSettings reads the destinations file. A missing file is no destinations and the default repeat period;
// a file in the first format is read as if it had been upgraded.
func LoadSettings(path string) (Settings, error) {
	set, _, err := load(path)

	return set, err
}

// Load reads the destinations of the destinations file.
func Load(path string) ([]Destination, error) {
	set, err := LoadSettings(path)

	return set.Destinations, err
}

// Save writes the destinations, keeping the repeat period already in the file.
func Save(path string, ds []Destination) error {
	set, err := LoadSettings(path)
	if err != nil {
		set.RepeatSeconds = DefaultRepeatSeconds
	}

	set.Destinations = ds

	return SaveSettings(path, set)
}

// SaveSettings writes the destinations file atomically.
func SaveSettings(path string, s Settings) error {
	out := make([]Destination, 0, len(s.Destinations))

	for _, d := range s.Destinations {
		if d.Failures == nil {
			d.Failures = []EventID{}
		}

		out = append(out, d)
	}

	b, err := json.MarshalIndent(file{RepeatSeconds: s.RepeatSeconds, SMTP: s.SMTP, Destinations: out}, "", "  ")
	if err != nil {
		return errors.Wrap(err, "unable to encode notification destinations")
	}

	return errors.Wrap(atomicfile.Write(path, bytes.NewReader(append(b, '\n'))), "unable to write notification destinations")
}

// Upgrade rewrites a destinations file in the first format into the current one.
func Upgrade(path string) error {
	set, upgraded, err := load(path)
	if err != nil || !upgraded {
		return err
	}

	return SaveSettings(path, set)
}

// NewDestination returns a destination with the settings a new one starts with: every failure type, no
// immediate success ping, no digest.
func NewDestination(id, typ, name, target string) Destination {
	return Destination{
		ID: id, Type: typ, Name: name, Target: target,
		Failures: append([]EventID(nil), FailureEvents...),
		Digest:   Digest{Freq: FreqOff, Time: DefaultDigestTime},
	}
}

// Defaults are the destinations a new setup starts with: a macOS notification, plus an iMessage when a
// recipient was already set.
func Defaults(imessageTo string) []Destination {
	ds := []Destination{NewDestination("mac", TypeMac, "This Mac", "")}

	if to := strings.TrimSpace(imessageTo); to != "" {
		ds = append(ds, NewDestination(IMessageDestinationID, TypeIMessage, "iPhone", to))
	}

	return ds
}

// EnsureDefaults creates the destinations file when there is none.
func EnsureDefaults(path, imessageTo string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}

	return Save(path, Defaults(imessageTo))
}
