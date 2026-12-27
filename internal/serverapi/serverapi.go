// Package serverapi contains GO types corresponding to Kopia server API.
package serverapi

import (
	"encoding/json"
	"time"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/format"
	"github.com/kopia/kopia/repo/manifest"
	"github.com/kopia/kopia/repo/object"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
	"github.com/kopia/kopia/snapshot/restore"
	"github.com/kopia/kopia/snapshot/upload"
)

// StatusResponse is the response of 'status' HTTP API command.
// StorageUsageResponse describes the total size of all blobs in repository storage.
type StorageUsageResponse struct {
	TotalBytes int64     `json:"totalBytes"`
	BlobCount  int64     `json:"blobCount"`
	ComputedAt time.Time `json:"computedAt"`
	ElapsedMS  int64     `json:"elapsedMs"`

	// Running is true while a calculation is in progress in the background; StartedAt is when it began.
	Running   bool      `json:"running,omitempty"`
	StartedAt time.Time `json:"startedAt,omitempty"`
	// Error is the failure of the most recent calculation, if it failed.
	Error string `json:"error,omitempty"`
}

// ContentStatsResponse describes the repository's content index as of ComputedAt: how much live data it
// holds and how much is marked deleted but not yet reclaimed by maintenance. Unlike StorageUsageResponse,
// this reads the already-loaded content index instead of listing blobs in storage, so it is fast enough to
// compute synchronously on every request.
type ContentStatsResponse struct {
	TotalBytes           int64     `json:"totalBytes"`
	LogicalBytes         int64     `json:"logicalBytes"`
	PendingDeletionBytes int64     `json:"pendingDeletionBytes"`
	ContentCount         int64     `json:"contentCount"`
	ComputedAt           time.Time `json:"computedAt"`
}

// PendingDeleteResponse reports how many bytes of real, verified garbage kopia's own full maintenance most
// recently found in storage -- held back only by the safety-age window before it's actually deleted
// (maintenance.TaskDeleteOrphanedBlobsFull's RetainedTotalSize). It is never computed by the request that
// reads it: it's a byproduct of each full maintenance cycle, cached (in memory and to disk) so a page
// opened later can read the last run's own number right away. Zero/empty ComputedAt means no full
// maintenance run has reported one yet.
type PendingDeleteResponse struct {
	Bytes      int64     `json:"bytes"`
	ComputedAt time.Time `json:"computedAt"`
}

type StatusResponse struct {
	Connected          bool           `json:"connected"`
	ConfigFile         string         `json:"configFile,omitempty"`
	FormatVersion      format.Version `json:"formatVersion,omitempty"`
	Hash               string         `json:"hash,omitempty"`
	Encryption         string         `json:"encryption,omitempty"`
	ECC                string         `json:"ecc,omitempty"`
	ECCOverheadPercent int            `json:"eccOverheadPercent,omitempty"`
	Splitter           string         `json:"splitter,omitempty"`
	MaxPackSize        int            `json:"maxPackSize,omitempty"`
	Storage            string         `json:"storage,omitempty"`
	// StorageLocation is a short, human-readable rendering of where Storage actually points -- a
	// filesystem path, a bucket, an sftp/webdav address -- for display, never parsed back.
	StorageLocation            string `json:"storageLocation,omitempty"`
	APIServerURL               string `json:"apiServerURL,omitempty"`
	SupportsContentCompression bool   `json:"supportsContentCompression"`

	repo.ClientOptions

	// non-empty while the repository is being initialized (opened, created or connected).
	InitRepoTaskID string `json:"initTaskID,omitempty"`
}

// SourcesResponse is the response of 'sources' HTTP API command.
type SourcesResponse struct {
	LocalUsername string `json:"localUsername"`
	LocalHost     string `json:"localHost"`

	// if set to true, current repository supports accessing data for other users.
	MultiUser bool `json:"multiUser"`

	Sources []*SourceStatus `json:"sources"`
}

// SourceStatus describes the status of a single source.
type SourceStatus struct {
	Source           snapshot.SourceInfo     `json:"source"`
	Status           string                  `json:"status"`
	SchedulingPolicy policy.SchedulingPolicy `json:"schedule"`
	LastSnapshot     *snapshot.Manifest      `json:"lastSnapshot,omitempty"`
	NextSnapshotTime *time.Time              `json:"nextSnapshotTime,omitempty"`
	UploadCounters   *upload.Counters        `json:"upload,omitempty"`
	CurrentTask      string                  `json:"currentTask,omitempty"`
	// Overdue is set when the newest snapshot is older than the source's schedule allows (the limit the backup
	// health check uses); paused sources are never overdue.
	Overdue bool `json:"overdue,omitempty"`
	// LastRun is when a snapshot attempt last finished successfully, whether or not it saved a new manifest --
	// RetentionPolicy.IgnoreIdenticalSnapshots can finish a run with nothing to save. LastSnapshot alone then
	// still shows the last time anything actually changed, which is correct, but looks like the source stopped
	// being backed up when it was in fact checked more recently and found unchanged. LastRun is stamped after
	// EVERY successful attempt, including ones that did save a new manifest -- comparing it to LastSnapshot's
	// own StartTime can't tell the two cases apart, since LastRun is always after StartTime either way. Use
	// LastRunUnchanged for that instead.
	LastRun *time.Time `json:"lastRun,omitempty"`
	// LastRunUnchanged is true when the attempt LastRun refers to found nothing new to save (so LastSnapshot
	// is from an earlier, unrelated attempt), false when LastRun refers to the same attempt that produced the
	// current LastSnapshot. Only meaningful when LastRun is set.
	LastRunUnchanged bool `json:"lastRunUnchanged,omitempty"`
	// DeferredReason is set when a scheduled snapshot that would otherwise be due right now is instead
	// being held back -- currently only a lid-closed power state keepAwake can't override (see
	// internal/server/power.go) -- naming why, for display. LastSnapshot/LastRun are untouched: a
	// deferred attempt never happened, so there is nothing to update them to.
	DeferredReason string `json:"deferredReason,omitempty"`
	// LastAttemptFailed is true when the newest Snapshot attempt against this source ended FAILED or
	// CANCELED rather than succeeding. LastSnapshot/LastRun might still show an older, successful attempt
	// from before -- without this, the source's chip would read as healthy even though the most recent
	// try actually broke. Self-clearing the moment a later attempt succeeds, same as the backup health
	// check this is shared with (see taskstore.RecentTaskFailures). LastAttemptError is empty when this
	// is false.
	LastAttemptFailed bool   `json:"lastAttemptFailed,omitempty"`
	LastAttemptError  string `json:"lastAttemptError,omitempty"`
}

// PolicyListEntry describes single policy.
type PolicyListEntry struct {
	ID     string              `json:"id"`
	Target snapshot.SourceInfo `json:"target"`
	Policy *policy.Policy      `json:"policy"`
}

// PoliciesResponse is the response of 'policies' HTTP API command.
type PoliciesResponse struct {
	Policies []*PolicyListEntry `json:"policies"`
}

// Empty represents empty request/response.
type Empty struct{}

// APIErrorCode indicates machine-readable error code returned in API responses.
type APIErrorCode string

// Supported error codes.
const (
	ErrorInternal           APIErrorCode = "INTERNAL"
	ErrorAlreadyConnected   APIErrorCode = "ALREADY_CONNECTED"
	ErrorAlreadyInitialized APIErrorCode = "ALREADY_INITIALIZED"
	ErrorInvalidPassword    APIErrorCode = "INVALID_PASSWORD"
	ErrorInvalidToken       APIErrorCode = "INVALID_TOKEN"
	ErrorMalformedRequest   APIErrorCode = "MALFORMED_REQUEST"
	ErrorNotConnected       APIErrorCode = "NOT_CONNECTED"
	ErrorNotFound           APIErrorCode = "NOT_FOUND"
	ErrorNotInitialized     APIErrorCode = "NOT_INITIALIZED"
	ErrorPathNotFound       APIErrorCode = "PATH_NOT_FOUND"
	ErrorStorageConnection  APIErrorCode = "STORAGE_CONNECTION"
	ErrorAccessDenied       APIErrorCode = "ACCESS_DENIED"
	ErrorDeleteIncomplete   APIErrorCode = "DELETE_INCOMPLETE"
)

// ErrorResponse represents error response.
type ErrorResponse struct {
	Code  APIErrorCode `json:"code"`
	Error string       `json:"error"`
}

// SourceActionResponse is a per-source response.
type SourceActionResponse struct {
	Success bool `json:"success"`
}

// MultipleSourceActionResponse contains per-source responses for all sources targeted by API command.
type MultipleSourceActionResponse struct {
	Sources map[string]SourceActionResponse `json:"sources"`
}

// CreateRepositoryRequest contains request to create a repository in a given storage.
type CreateRepositoryRequest struct {
	ConnectRepositoryRequest
	NewRepositoryOptions repo.NewRepositoryOptions `json:"options"`
}

// CheckRepositoryExistsRequest returns success if a repository exists in a given storage, ErrorNotInitialized if not.
type CheckRepositoryExistsRequest struct {
	Storage blob.ConnectionInfo `json:"storage"`
}

// CreateS3BucketRequest asks the server to create the S3 bucket described by Storage, so the Add
// Target dialog can provision brand-new storage without the user leaving Kopia's own UI.
type CreateS3BucketRequest struct {
	Storage blob.ConnectionInfo `json:"storage"`
}

// ConnectRepositoryRequest contains request to connect to a repository.
type ConnectRepositoryRequest struct {
	Storage             blob.ConnectionInfo `json:"storage"`
	Password            string              `json:"password"`
	Token               string              `json:"token"` // when set, overrides Storage and Password
	APIServer           *repo.APIServerInfo `json:"apiServer"`
	ClientOptions       repo.ClientOptions  `json:"clientOptions"`
	SyncWaitTimeSeconds int                 `json:"syncWaitTime"` // if non-zero, force particular wait time, negative == forever
}

// RegisteredRepoStatus is one entry in the multi-repo registry, plus whether it's currently connected.
type RegisteredRepoStatus struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	ConfigFile  string `json:"configFile"`
	Connected   bool   `json:"connected"`
	// StorageType is this repo's connected blob storage type (e.g. "s3", "filesystem"), or "" if not
	// currently connected. Purely informational -- explains why EffectiveStallTimeoutSeconds is what it is.
	StorageType string `json:"storageType,omitempty"`
	// StallTimeoutSeconds is this repo's explicit stall-timeout override (see
	// taskstore.RegisteredRepo.StallTimeoutSeconds), 0 if none is set.
	StallTimeoutSeconds int `json:"stallTimeoutSeconds"`
	// EffectiveStallTimeoutSeconds is what actually applies right now: StallTimeoutSeconds if set, else the
	// storage-type default (see Server.storageStallTimeout).
	EffectiveStallTimeoutSeconds int `json:"effectiveStallTimeoutSeconds"`
}

// ReposResponse lists every repo the server knows about.
type ReposResponse struct {
	Repos []RegisteredRepoStatus `json:"repos"`
}

// AddRepoRequest registers an already-existing repository.config with the server and connects it.
// Password is optional: if the server can't resolve id's password from its own keychain (e.g. this repo
// was never connected from this machine before), Password is used once and persisted the same way the
// legacy repo's own password is.
type AddRepoRequest struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	ConfigFile  string `json:"configFile"`
	Password    string `json:"password,omitempty"`
}

// UpdateRepoRequest renames an already-registered repo's display name and/or sets its stall-timeout
// override. Id and config file are immutable once registered -- these are the only mutable fields.
type UpdateRepoRequest struct {
	DisplayName string `json:"displayName"`
	// StallTimeoutSeconds, when non-nil, sets this repo's stall-timeout override: 0 clears it (fall back
	// to the storage-type default), a positive value (range-validated server-side) sets it explicitly. nil
	// leaves the current override untouched.
	StallTimeoutSeconds *int `json:"stallTimeoutSeconds,omitempty"`
}

// CreateTargetRequest creates or connects a brand-new target -- a second (or Nth) repository, registered
// and connected under a fresh server-generated id. Unlike CreateRepositoryRequest/ConnectRepositoryRequest,
// it never touches the legacy single repo and always writes its own dedicated repository.config.
type CreateTargetRequest struct {
	DisplayName string `json:"displayName"`
	ConnectRepositoryRequest
	// NewRepositoryOptions is nil to connect to already-existing storage, non-nil to initialize new
	// storage first (mirrors CreateRepositoryRequest's NewRepositoryOptions, but as a pointer so "connect"
	// vs "create" can be distinguished in a single request shape).
	NewRepositoryOptions *repo.NewRepositoryOptions `json:"options,omitempty"`
}

// AlgorithmInfo is an information about a single algorithm.
type AlgorithmInfo struct {
	ID         string `json:"id"`
	Deprecated bool   `json:"deprecated"`
}

// SupportedAlgorithmsResponse returns the list of supported algorithms for repository creation.
type SupportedAlgorithmsResponse struct {
	DefaultHashAlgorithm       string `json:"defaultHash"`
	DefaultEncryptionAlgorithm string `json:"defaultEncryption"`
	DefaultECCAlgorithm        string `json:"defaultEcc"`
	DefaultSplitterAlgorithm   string `json:"defaultSplitter"`

	SupportedHashAlgorithms        []AlgorithmInfo `json:"hash"`
	SupportedEncryptionAlgorithms  []AlgorithmInfo `json:"encryption"`
	SupportedECCAlgorithms         []AlgorithmInfo `json:"ecc"`
	SupportedSplitterAlgorithms    []AlgorithmInfo `json:"splitter"`
	SupportedCompressionAlgorithms []AlgorithmInfo `json:"compression"`
}

// CreateSnapshotSourceRequest contains request to create snapshot source and optionally create first snapshot.
type CreateSnapshotSourceRequest struct {
	Path           string         `json:"path"`
	CreateSnapshot bool           `json:"createSnapshot"`
	Policy         *policy.Policy `json:"policy"` // policy to set on the path
}

// CreateSnapshotSourceResponse contains response of creating snapshot source.
type CreateSnapshotSourceResponse struct {
	SnapshotStarted bool `json:"snapshotted"` // whether snapshotting has been started
}

// UnassignSourceRequest removes a source from one repo (multi-repo Stage 6). KeepSnapshots leaves the
// source's manifests and policy in that repo -- its retention still applies, and no new snapshot will
// ever be scheduled there again unless the source is assigned to it again. Without KeepSnapshots, every
// manifest and the policy are deleted outright (same effect as DeleteSnapshotsRequest.DeleteSourceAndPolicy,
// scoped to this one repo).
type UnassignSourceRequest struct {
	Source        snapshot.SourceInfo `json:"source"`
	KeepSnapshots bool                `json:"keepSnapshots"`
}

// ForgetSourceRequest deletes a source entirely -- distinct from UnassignSourceRequest, which only ever
// touches one repo and never removes the source's own record (see schemaConfigKnownSources). The caller
// is expected to have already unassigned the source from every repo it cared to keep snapshots on or
// delete data from; this just forgets the source itself, including when it already has zero targets.
type ForgetSourceRequest struct {
	Source snapshot.SourceInfo `json:"source"`
}

// AllSourcesResponse lists every source across every connected repo, grouped by path (multi-repo Stage 6).
type AllSourcesResponse struct {
	LocalUsername string `json:"localUsername"`
	LocalHost     string `json:"localHost"`
	MultiUser     bool   `json:"multiUser"`

	Sources []*SourceGroup `json:"sources"`
}

// SourceGroup is one source path and every repo it is currently assigned to. Repos can be empty -- a
// source can legitimately have zero targets, e.g. right after its last target was unassigned -- in which
// case it's still listed, just with nothing in Repos, rather than disappearing.
type SourceGroup struct {
	Source snapshot.SourceInfo `json:"source"`
	Repos  []*RepoSourceStatus `json:"repos"`
}

// RepoSourceStatus is one repo's own status for a source that is assigned to it.
type RepoSourceStatus struct {
	RepoID      string        `json:"repoId"`
	DisplayName string        `json:"displayName"`
	Status      *SourceStatus `json:"status"`
	// Disconnected is true when RepoID is not currently connected, so Status is its last cached value
	// (see taskstore.SaveSourceStatus), not a live read -- it can be stale and never reflects a current
	// upload, pause, or policy change made on a different connected repo.
	Disconnected bool `json:"disconnected,omitempty"`
}

// Snapshot describes single snapshot entry.
type Snapshot struct {
	ID               manifest.ID          `json:"id"`
	Description      string               `json:"description"`
	StartTime        fs.UTCTimestamp      `json:"startTime"`
	EndTime          fs.UTCTimestamp      `json:"endTime"`
	IncompleteReason string               `json:"incomplete,omitempty"`
	Summary          *fs.DirectorySummary `json:"summary"`
	RootEntry        string               `json:"rootID"`
	RetentionReasons []string             `json:"retention"`
	Pins             []string             `json:"pins"`
}

// SnapshotCheck says a snapshot was found still identical to its source: how many times, and when.
type SnapshotCheck struct {
	SnapshotID   manifest.ID `json:"snapshotId"`
	RootID       string      `json:"rootId"`
	FirstChecked time.Time   `json:"firstChecked"`
	LastChecked  time.Time   `json:"lastChecked"`
	Checks       int         `json:"checks"`
}

// SnapshotsResponse contains a list of snapshots.
type SnapshotsResponse struct {
	Snapshots []*Snapshot `json:"snapshots"`
	// Checks are runs that found the source unchanged since a listed snapshot: nothing new was saved, so each
	// is kept against the snapshot it vouches for.
	Checks          []*SnapshotCheck `json:"checks"`
	UnfilteredCount int              `json:"unfilteredCount"`
	UniqueCount     int              `json:"uniqueCount"`
}

// SnapshotStorageStat describes how much data one snapshot added to the repository.
type SnapshotStorageStat struct {
	ID manifest.ID `json:"id"`
	// bytes stored (compressed) for content first seen in this snapshot; depends on snapshot order.
	NewBytes int64 `json:"newBytes"`
	// bytes before compression for the same content.
	NewOriginalBytes int64 `json:"newOriginalBytes"`
	NewFiles         int32 `json:"newFiles"`
	NewDirs          int32 `json:"newDirs"`
}

// SnapshotStorageStatsResponse contains the storage cost of each snapshot of one source.
type SnapshotStorageStatsResponse struct {
	Snapshots []*SnapshotStorageStat `json:"snapshots"`
}

// SnapshotDiffEntry is one difference between two snapshots. A directory that exists in only one
// of them is a single entry that carries its totals.
type SnapshotDiffEntry struct {
	Path    string `json:"path"`
	Change  string `json:"change"` // added, removed or modified
	IsDir   bool   `json:"isDir"`
	OldSize int64  `json:"oldSize"`
	NewSize int64  `json:"newSize"`
	// files under an added or removed directory
	Files int64 `json:"files,omitempty"`
}

// SnapshotDiffResponse lists what changed between two snapshots of one source.
type SnapshotDiffResponse struct {
	Source    snapshot.SourceInfo  `json:"source"`
	From      *Snapshot            `json:"from"`
	To        *Snapshot            `json:"to"`
	Entries   []*SnapshotDiffEntry `json:"entries"`
	Truncated bool                 `json:"truncated"`
	// totals count every changed file, also when the list is truncated
	Added        int64 `json:"added"`
	Removed      int64 `json:"removed"`
	Modified     int64 `json:"modified"`
	AddedBytes   int64 `json:"addedBytes"`
	RemovedBytes int64 `json:"removedBytes"`
	// sum of (new size - old size) over modified files
	ModifiedDeltaBytes int64 `json:"modifiedDeltaBytes"`
}

// DeleteSnapshotsRequest contains request to delete a number of snapshots and optionally the
// entire snapshot source.
type DeleteSnapshotsRequest struct {
	SourceInfo            snapshot.SourceInfo `json:"source"`
	SnapshotManifestIDs   []manifest.ID       `json:"snapshotManifestIds"`
	DeleteSourceAndPolicy bool                `json:"deleteSourceAndPolicy"`
}

// EditSnapshotsRequest contains request to edit one or more snapshots.
type EditSnapshotsRequest struct {
	Snapshots      []manifest.ID `json:"snapshots"`
	NewDescription *string       `json:"description"`
	AddPins        []string      `json:"addPins"`
	RemovePins     []string      `json:"removePins"`
}

// MountSnapshotRequest contains request to mount a snapshot.
type MountSnapshotRequest struct {
	Root string `json:"root"`
}

// UnmountSnapshotRequest contains request to unmount a snapshot.
type UnmountSnapshotRequest struct {
	Root string `json:"root"`
}

// MountedSnapshot describes single mounted snapshot.
type MountedSnapshot struct {
	Path string    `json:"path"`
	Root object.ID `json:"root"`
}

// MountedSnapshots describes single mounted snapshot.
type MountedSnapshots struct {
	Items []*MountedSnapshot `json:"items"`
}

// CurrentUserResponse is the response of 'current-user' HTTP API command.
type CurrentUserResponse struct {
	Username string `json:"username"`
	Hostname string `json:"hostname"`
}

// TaskListResponse contains a list of tasks.
type TaskListResponse struct {
	Tasks []uitask.Info `json:"tasks"`
	// Total is how many tasks match the query, which can be more than were returned.
	Total int `json:"total"`
	// History is true when tasks are kept permanently (otherwise only recent ones are available).
	History bool `json:"history"`
	// Kinds lists the kinds of tasks that can be filtered on.
	Kinds []string `json:"kinds,omitempty"`
}

// TaskErrorsResponse lists the files that failed in a snapshot task.
type TaskErrorsResponse struct {
	// Source is the folder of the snapshot source; the paths of the errors are relative to it.
	Source string `json:"source"`
	// UserName and Host complete the source, to find its policy.
	UserName string `json:"userName"`
	Host     string `json:"host"`
	// SnapshotID is the snapshot the task made, empty when it made none.
	SnapshotID string      `json:"snapshotId,omitempty"`
	Errors     []TaskError `json:"errors"`
}

// SnapshotTaskResponse names the snapshot task that made a snapshot; TaskID is empty when none is on record.
type SnapshotTaskResponse struct {
	TaskID string `json:"taskId"`
}

// TaskError is a file or directory that could not be backed up.
type TaskError struct {
	Path  string `json:"path"`
	Error string `json:"error"`
	// Kind is the cause (permission, missing, busy or other) and Ignored says an ignore rule hides the error.
	Kind    string `json:"kind"`
	Ignored bool   `json:"ignored,omitempty"`
}

// TaskLogResponse contains a task log.
type TaskLogResponse struct {
	Logs []json.RawMessage `json:"logs"` // formatted as uitask.LogEntry
}

// RestoreRequest contains request to restore an object (file or directory) to a given destination.
type RestoreRequest struct {
	Root string `json:"root"`

	Filesystem *restore.FilesystemOutput `json:"fsOutput"`

	ZipFile         string `json:"zipFile"`
	UncompressedZip bool   `json:"uncompressedZip"`

	TarFile string          `json:"tarFile"`
	Options restore.Options `json:"options"`
}

// EstimateRequest contains request to estimate the size of the snapshot in a given root.
type EstimateRequest struct {
	Root                 string         `json:"root"`
	MaxExamplesPerBucket int            `json:"maxExamplesPerBucket"`
	PolicyOverride       *policy.Policy `json:"policyOverride"`
}

// ResolvePolicyRequest contains request structure to ResolvePolicy.
type ResolvePolicyRequest struct {
	Updates                  *policy.Policy `json:"updates"`
	NumUpcomingSnapshotTimes int            `json:"numUpcomingSnapshotTimes"` // if > 0, return N UpcomingSnapshotTimes
}

// ResolvePolicyResponse returns the resolved details about a single policy.
type ResolvePolicyResponse struct {
	Effective             *policy.Policy     `json:"effective"`
	Definition            *policy.Definition `json:"definition"`
	Defined               *policy.Policy     `json:"defined"`
	UpcomingSnapshotTimes []time.Time        `json:"upcomingSnapshotTimes"`
	SchedulingError       string             `json:"schedulingError,omitempty"`
	UpcomingVerifyTimes   []time.Time        `json:"upcomingVerifyTimes"`
	VerifySchedulingError string             `json:"verifySchedulingError,omitempty"`
}

// UpcomingTask is one scheduled snapshot or verify that has not run yet.
type UpcomingTask struct {
	Time   time.Time           `json:"time"`
	Kind   string              `json:"kind"` // Snapshot or Verify
	Source snapshot.SourceInfo `json:"source"`
	RepoID string              `json:"repoId"` // which of the source's assigned repos this task runs against
}

// UpcomingTasksResponse lists the next scheduled tasks across every source, soonest first.
type UpcomingTasksResponse struct {
	Tasks []UpcomingTask `json:"tasks"`
}

// ResolvePathRequest contains request to resolve a particular path to ResolvePathResponse.
type ResolvePathRequest struct {
	Path string `json:"path"`
}

// ResolvePathResponse contains response to resolve a particular path.
type ResolvePathResponse struct {
	SourceInfo snapshot.SourceInfo `json:"source"`
}

// ListDirectoryRequest asks the server to list the subdirectories of a path on the machine the
// server runs on -- used to browse for a filesystem storage location without a native file picker.
// An empty Path lists a sensible starting point (the server process's home directory).
type ListDirectoryRequest struct {
	Path string `json:"path"`
}

// CreateDirectoryRequest asks the server to create one new folder, Name, inside the existing folder Parent.
type CreateDirectoryRequest struct {
	Parent string `json:"parent"`
	Name   string `json:"name"`
}

// CreateDirectoryResponse is the full path of the folder just created.
type CreateDirectoryResponse struct {
	Path string `json:"path"`
}

// DirectoryEntry is one subdirectory returned by ListDirectoryRequest.
type DirectoryEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// ListDirectoryResponse is the response to ListDirectoryRequest.
type ListDirectoryResponse struct {
	// Path is the resolved, absolute directory that was listed.
	Path string `json:"path"`
	// Parent is Path's parent directory, or "" if Path is already a filesystem root.
	Parent string `json:"parent"`
	// Entries lists Path's subdirectories, alphabetically, excluding dotfiles.
	Entries []DirectoryEntry `json:"entries"`
}

// CLIInfo contains CLI information.
type CLIInfo struct {
	Executable string `json:"executable"`
}

// UIPreferences represents JSON object storing UI preferences.
type UIPreferences struct {
	BytesStringBase2       bool   `json:"bytesStringBase2"`       // If `true`, display storage values in base-2 (default is base-10)
	DefaultSnapshotViewAll bool   `json:"defaultSnapshotViewAll"` // If `true` default to showing all snapshots (default is local snapshots)
	Theme                  string `json:"theme"`                  // Specifies the theme used by the UI
	FontSize               string `json:"fontSize"`               // Specifies the font size used by the UI
	PageSize               int    `json:"pageSize"`               // A page size; the actual possible values will only be provided by the frontend
	Language               string `json:"language"`               // Specifies the language used by the UI
	Locale                 string `json:"locale"`                 // Specifies the locale used by the UI for formatting numbers and dates
	KeepAwake              string `json:"keepAwake"`              // Prevent macOS sleep while snapshots run: "" or "never", "idle" (any power source), "ac" (only on AC power)
	VerifierIMessageTo     string `json:"verifierIMessageTo"`     // Phone number or Apple ID that receives an iMessage when the backup health check fails ("" sends none)
	DateFormat             string `json:"dateFormat"`             // How summary pages write dates: "medium" (Oct 26, 2026, 7:00 AM), "numeric" (10/26/2026, 7:00 AM) or "iso" (2026-10-26 07:00)
	// WakeGraceSeconds is how long, after the server detects a gap consistent with the machine having just
	// woken from sleep, it defers starting new Snapshot/Verify/Maintenance work and holds off reporting
	// snapshots as stale -- the connection is often still settling right after a real wake. 0 (unset) uses
	// the default, 5 minutes.
	WakeGraceSeconds int `json:"wakeGraceSeconds"`
	// RetryTierThresholdHours divides a Snapshot or Verify source's automatic retries into two tiers: if
	// its own schedule would next run again within this many hours, retrying it is "often"; otherwise
	// "occasional". It also floors how soon an occasional-tier source's next automatic cycle may start
	// after its last completion. 0 (unset) uses the default, 1 hour.
	RetryTierThresholdHours float64 `json:"retryTierThresholdHours"`
	// OftenRetryCount/OftenRetryIntervalMinutes is the retry burst every failed automatic Snapshot/Verify
	// attempt gets, regardless of tier: this many retries, this many minutes apart, before an often-tier
	// source gives up for the cycle. 0 (unset) uses the defaults, 3 retries 1 minute apart.
	OftenRetryCount           int `json:"oftenRetryCount"`
	OftenRetryIntervalMinutes int `json:"oftenRetryIntervalMinutes"`
	// OccasionalRetryCount/OccasionalRetryIntervalMinutes is the extra retries an occasional-tier source
	// gets after its often burst is also exhausted, before it gives up for the cycle. 0 (unset) uses the
	// defaults, 5 retries 5 minutes apart.
	OccasionalRetryCount           int `json:"occasionalRetryCount"`
	OccasionalRetryIntervalMinutes int `json:"occasionalRetryIntervalMinutes"`
}

// VerifyFailure is a file that did not read back.
type VerifyFailure struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// VerifyCheck is the outcome of one backup health check.
type VerifyCheck struct {
	Name      string    `json:"name"`
	OK        bool      `json:"ok"`
	Detail    string    `json:"detail"`
	CheckedAt time.Time `json:"checkedAt"` // when this check last ran
	// FailureCount is how many files failed; Failures lists the first of them, and VerificationID names
	// the stored record with all of them (GET /api/v1/snapshots/verifications/{id}/failures).
	FailureCount   int             `json:"failureCount,omitempty"`
	Failures       []VerifyFailure `json:"failures,omitempty"`
	VerificationID int64           `json:"verificationId,omitempty"`
	// Sources are the sources this check's failure is about, when it has one (not every check does); the
	// banner uses it to show a chip and pick a useful action, e.g. "Snapshot now" for that exact source.
	Sources []snapshot.SourceInfo `json:"sources,omitempty"`
	// Items say, for each of Sources, why it is failing this check -- what an alert lists so it names the
	// folder and the reason, not only the check.
	Items []VerifyItem `json:"items,omitempty"`
	// ExclusionDrift is the "Exclusion rules match the policies" check's own per-target pattern breakdown,
	// when it has one -- see ExclusionDriftDetail. Detail's "N missing, M extra" count is a summary of this.
	ExclusionDrift []ExclusionDriftDetail `json:"exclusionDrift,omitempty"`
	// Dismissed is computed, not stored on the check: true once the user has dismissed this check while it
	// was failing for this same reason, until it changes or clears.
	Dismissed bool `json:"dismissed,omitempty"`
}

// VerifyItem is one source's reason for failing a health check.
type VerifyItem struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// ExclusionDriftDetail is one target's (a source path, or "global") worth of exclusion-rule drift: the
// patterns the Ignores page's rules expect that the policy doesn't have (Missing), and the ones the policy
// has that the rules don't know about (Extra) -- the actual content behind the exclusion check's otherwise
// opaque "N missing, M extra" count.
type ExclusionDriftDetail struct {
	Target  string   `json:"target"`
	Missing []string `json:"missing,omitempty"`
	Extra   []string `json:"extra,omitempty"`
}

// FailingSnapshot is one snapshot whose latest verification (of one mode) currently fails: one row in the
// health banner, with its own Verify and Details.
type FailingSnapshot struct {
	// ID is the verification's own id (not the snapshot's): pass it to POST /api/v1/verify/failing/dismiss.
	ID         int64     `json:"id"`
	SnapshotID string    `json:"snapshotId"`
	Source     string    `json:"source"`
	Mode       string    `json:"mode"` // "new", "sample" or "full" -- what Verify should re-run
	Percent    float64   `json:"percent"`
	FinishedAt time.Time `json:"finishedAt"`
	Files      int64     `json:"files"`
	ReadBytes  int64     `json:"readBytes"`
	ErrorCount int64     `json:"errorCount"`
	TaskID     string    `json:"taskId,omitempty"`
	Badge      string    `json:"badge"`  // short label for the row, e.g. "7 failed" or "New data"
	Detail     string    `json:"detail"` // the full reason, for a tooltip
}

// VerifyStatus is the current result of the backup health checks.
type VerifyStatus struct {
	Enabled        bool          `json:"enabled"`
	State          string        `json:"state"` // "unknown" until the first run, then "ok" or "failing"
	Since          time.Time     `json:"since"` // when the state last changed
	LastRun        *time.Time    `json:"lastRun,omitempty"`
	LastDeep       *time.Time    `json:"lastDeepRun,omitempty"`
	LastDeepTaskID string        `json:"lastDeepTaskId,omitempty"`
	DeepRunning    bool          `json:"deepRunning"` // the full check (Run full check now, or the daily one) is running right now
	Checks         []VerifyCheck `json:"checks"`
	// FailingSnapshots are the snapshots backing the failure, one row per broken (source, mode); empty when
	// the failure (if any) comes only from a check with no single snapshot to verify, such as freshness.
	FailingSnapshots []FailingSnapshot `json:"failingSnapshots"`
	// ClearedTaskIDs are recent Verify tasks whose result found a previous failure of the same source and
	// mode passing again, so the Tasks list can mark them as having resolved a problem.
	ClearedTaskIDs []string `json:"clearedTaskIds"`
}

// SearchRequest describes a search for files and directories across snapshots.
type SearchRequest struct {
	// Pattern is a wildcard (* and ?) matched case-insensitively against the entry name, or against
	// the path relative to the snapshot source when it contains a slash.
	Pattern string `json:"pattern"`
	// From and To restrict the search to snapshots started in this range (zero means unbounded).
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// SourcePath optionally restricts the search to snapshots of one source path.
	SourcePath string `json:"sourcePath,omitempty"`
	// SourcePaths restricts the search to snapshots of these source paths (in addition to SourcePath, when
	// both are given a snapshot must match one of them).
	SourcePaths []string `json:"sourcePaths,omitempty"`
	IncludeDirs bool     `json:"includeDirs,omitempty"`
	MaxResults  int      `json:"maxResults,omitempty"`
}

// SearchStartResponse is returned when a search is started.
type SearchStartResponse struct {
	ID string `json:"id"`
}

// SearchProgress reports how far a search has got.
type SearchProgress struct {
	SnapshotsTotal int   `json:"snapshotsTotal"`
	SnapshotsDone  int   `json:"snapshotsDone"`
	Directories    int64 `json:"directories"`
	Entries        int64 `json:"entries"`
}

// SearchResult is one version of a matching file or directory: identical content at the same path,
// together with the first and last snapshot (within the searched range) that contained it.
type SearchResult struct {
	Source        string    `json:"source"`
	Path          string    `json:"path"`
	Name          string    `json:"name"`
	IsDir         bool      `json:"isDir"`
	Size          int64     `json:"size"`
	ModTime       time.Time `json:"modTime"`
	ObjectID      string    `json:"objectId"`
	FirstSeen     time.Time `json:"firstSeen"`
	LastSeen      time.Time `json:"lastSeen"`
	SnapshotCount int       `json:"snapshotCount"`
	// Snapshots are the snapshots that contain this version, newest first. Capped at 500: SnapshotCount is
	// the true number.
	Snapshots []SearchSnapshot `json:"snapshots"`
}

// SearchSnapshot is one snapshot that contains a found version.
type SearchSnapshot struct {
	ID        string    `json:"id"`
	StartTime time.Time `json:"startTime"`
}

// SearchStatus is the state of a search and the results found so far.
type SearchStatus struct {
	ID        string         `json:"id"`
	Running   bool           `json:"running"`
	Canceled  bool           `json:"canceled,omitempty"`
	Error     string         `json:"error,omitempty"`
	Truncated bool           `json:"truncated,omitempty"`
	StartedAt time.Time      `json:"startedAt"`
	Progress  SearchProgress `json:"progress"`
	Results   []SearchResult `json:"results"`
}

// SearchSourceRange describes the snapshots that exist for one source.
type SearchSourceRange struct {
	Source string    `json:"source"`
	Path   string    `json:"path"`
	Count  int       `json:"count"`
	First  time.Time `json:"first"`
	Last   time.Time `json:"last"`
}

// SearchRangeResponse describes the time span covered by all snapshots, so a search only offers valid dates.
type SearchRangeResponse struct {
	Count   int                 `json:"count"`
	First   time.Time           `json:"first"`
	Last    time.Time           `json:"last"`
	Sources []SearchSourceRange `json:"sources"`
}
