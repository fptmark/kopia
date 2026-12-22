package notifydata

import (
	"fmt"
	"time"

	"github.com/kopia/kopia/internal/grpcapi"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/upload"
)

const durationPrecision = 100 * time.Millisecond

// ManifestWithError represents information about the snapshot manifest with optional error.
type ManifestWithError struct {
	Manifest snapshot.Manifest  `json:"manifest"` // may not be filled out if there was an error, Manifest.Source is always set.
	Previous *snapshot.Manifest `json:"previous"` // may not be filled out

	Error string `json:"error"` // will be present if there was an error

	Saved bool `json:"-"` // the snapshot manifest was written to the repository, so Manifest.ID must be set

	// Unchanged is true when the run finished and its root hash equals the previous complete snapshot's, so
	// nothing was saved: Previous is the snapshot it is identical to.
	Unchanged bool `json:"-"`

	// RetryInProgress is true when Error is set but the source's automatic retry-tier cycle (see
	// docs/retry-tiers.md) has not yet been exhausted -- another attempt is already queued soon, so this
	// failure alone should not escalate notification severity (see OverallStatusCode). Not serialized: it
	// is this server's own in-flight retry bookkeeping, not part of the snapshot's record.
	RetryInProgress bool `json:"-"`
}

// StartTimestamp returns the start time of the snapshot.
func (m *ManifestWithError) StartTimestamp() time.Time {
	return m.Manifest.StartTime.ToTime().UTC().Truncate(time.Second)
}

// EndTimestamp returns the end time of the snapshot.
func (m *ManifestWithError) EndTimestamp() time.Time {
	return m.Manifest.EndTime.ToTime().UTC().Truncate(time.Second)
}

// TotalSize returns the total size of the snapshot in bytes.
func (m *ManifestWithError) TotalSize() int64 {
	if m.Manifest.RootEntry == nil {
		return 0
	}

	if m.Manifest.RootEntry.DirSummary != nil {
		return m.Manifest.RootEntry.DirSummary.TotalFileSize
	}

	return m.Manifest.RootEntry.FileSize
}

// TotalSizeDelta returns the total size of the snapshot in bytes.
func (m *ManifestWithError) TotalSizeDelta() int64 {
	if m.Previous == nil {
		return 0
	}

	if m.Manifest.RootEntry == nil {
		return 0
	}

	if m.Manifest.RootEntry.DirSummary != nil && m.Previous.RootEntry.DirSummary != nil {
		return m.Manifest.RootEntry.DirSummary.TotalFileSize - m.Previous.RootEntry.DirSummary.TotalFileSize
	}

	return m.Manifest.RootEntry.FileSize
}

// TotalFiles returns the total number of files in the snapshot.
func (m *ManifestWithError) TotalFiles() int64 {
	if m.Manifest.RootEntry == nil {
		return 0
	}

	if m.Manifest.RootEntry.DirSummary != nil {
		return m.Manifest.RootEntry.DirSummary.TotalFileCount
	}

	return 1
}

// TotalFilesDelta returns the total number of new files in the snapshot.
func (m *ManifestWithError) TotalFilesDelta() int64 {
	if m.Previous == nil {
		return 0
	}

	if m.Manifest.RootEntry == nil || m.Previous.RootEntry == nil {
		return 0
	}

	if m.Manifest.RootEntry.DirSummary != nil && m.Previous.RootEntry.DirSummary != nil {
		return m.Manifest.RootEntry.DirSummary.TotalFileCount - m.Previous.RootEntry.DirSummary.TotalFileCount
	}

	return 1
}

// TotalDirs returns the total number of directories in the snapshot.
func (m *ManifestWithError) TotalDirs() int64 {
	if m.Manifest.RootEntry == nil {
		return 0
	}

	if m.Manifest.RootEntry.DirSummary != nil {
		return m.Manifest.RootEntry.DirSummary.TotalDirCount
	}

	return 0
}

// TotalDirsDelta returns the total number of new directories in the snapshot.
func (m *ManifestWithError) TotalDirsDelta() int64 {
	if m.Previous == nil {
		return 0
	}

	if m.Manifest.RootEntry == nil || m.Previous.RootEntry == nil {
		return 0
	}

	if m.Manifest.RootEntry.DirSummary != nil && m.Previous.RootEntry.DirSummary != nil {
		return m.Manifest.RootEntry.DirSummary.TotalDirCount - m.Previous.RootEntry.DirSummary.TotalDirCount
	}

	return 0
}

// Duration returns the duration of the snapshot.
func (m *ManifestWithError) Duration() time.Duration {
	return time.Duration(m.Manifest.EndTime - m.Manifest.StartTime).Round(durationPrecision)
}

// Status codes.
const (
	StatusCodeIncomplete = "incomplete"
	StatusCodeFatal      = "fatal"
	StatusCodeWarnings   = "warnings"
	StatusCodeSuccess    = "success"
)

// StatusCode returns the status code of the manifest.
func (m *ManifestWithError) StatusCode() string {
	if m.Error != "" {
		return StatusCodeFatal
	}

	// "limit reached" means a configured policy limit cut the snapshot short -- worth a warning, unlike
	// "canceled" (an intentional stop: pause, shutdown, or an explicit cancel request) or "checkpoint" (an
	// intermediate save during a still-running upload), neither of which the user needs telling about.
	if m.Manifest.IncompleteReason == upload.IncompleteReasonLimitReached {
		return StatusCodeWarnings
	}

	if m.Manifest.IncompleteReason != "" {
		return StatusCodeIncomplete
	}

	if m.Manifest.RootEntry != nil && m.Manifest.RootEntry.DirSummary != nil {
		if m.Manifest.RootEntry.DirSummary.FatalErrorCount > 0 {
			return StatusCodeFatal
		}

		if m.Manifest.RootEntry.DirSummary.IgnoredErrorCount > 0 {
			return StatusCodeWarnings
		}
	}

	return StatusCodeSuccess
}

// MultiSnapshotStatus represents the status of multiple snapshots.
type MultiSnapshotStatus struct {
	Snapshots []*ManifestWithError `json:"snapshots"`
}

// EventArgsType returns the type of event arguments for MultiSnapshotStatus.
func (m MultiSnapshotStatus) EventArgsType() grpcapi.NotificationEventArgType {
	return grpcapi.NotificationEventArgType_ARG_TYPE_MULTI_SNAPSHOT_STATUS
}

// OverallStatusCode returns the overall status of the snapshots (StatusCodeSuccess, StatusCodeWarnings, or StatusCodeFatal).
func (m MultiSnapshotStatus) OverallStatusCode() string {
	var hasWarnings, hasErrors bool

	for _, s := range m.Snapshots {
		switch s.StatusCode() {
		case StatusCodeFatal:
			// A failure that's still mid-retry-burst doesn't, by itself, make this report worth sending --
			// see RetryInProgress and docs/retry-tiers.md. It still shows up in the report's own data
			// (Error stays set) if something else in the batch does escalate severity.
			if !s.RetryInProgress {
				hasErrors = true
			}
		case StatusCodeWarnings:
			hasWarnings = true
		}
	}

	if hasErrors {
		return StatusCodeFatal
	}

	if hasWarnings {
		return StatusCodeWarnings
	}

	return StatusCodeSuccess
}

// OverallStatus returns the overall status of the snapshots.
func (m MultiSnapshotStatus) OverallStatus() string {
	var (
		numErrors  int
		numSuccess int
	)

	for _, s := range m.Snapshots {
		switch s.StatusCode() {
		case StatusCodeFatal:
			// Mirrors OverallStatusCode: a failure still mid-retry-burst isn't a counted failure in the
			// human-readable summary either -- it's not yet final.
			if !s.RetryInProgress {
				numErrors++
			}
		case StatusCodeSuccess:
			numSuccess++
		}
	}

	if numErrors == 0 {
		if len(m.Snapshots) == 1 {
			return fmt.Sprintf("Successfully created a snapshot of %v", m.Snapshots[0].Manifest.Source.Path)
		}

		return fmt.Sprintf("Successfully created %d snapshots", len(m.Snapshots))
	}

	if len(m.Snapshots) == 1 {
		return fmt.Sprintf("Failed to create a snapshot of %v", m.Snapshots[0].Manifest.Source.Path)
	}

	return fmt.Sprintf("Failed to create %v of %v snapshots", numErrors, len(m.Snapshots))
}
