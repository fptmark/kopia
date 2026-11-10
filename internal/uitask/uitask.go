package uitask

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"sync"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/kopia/kopia/repo/content"
	"github.com/kopia/kopia/repo/logging"
)

// Status describes the status of UI Task.
type Status string

// Supported task statuses.
const (
	StatusRunning   Status = "RUNNING"
	StatusCanceling Status = "CANCELING"
	StatusCanceled  Status = "CANCELED"
	StatusSuccess   Status = "SUCCESS"
	StatusFailed    Status = "FAILED"
)

// IsFinished returns true if the given status is finished.
func (s Status) IsFinished() bool {
	switch s {
	case StatusCanceled, StatusSuccess, StatusFailed:
		return true
	default:
		return false
	}
}

// LogLevel represents the log level associated with LogEntry.
type LogLevel int

// supported log levels.
const (
	LogLevelDebug LogLevel = iota
	LogLevelInfo
	LogLevelWarning
	LogLevelError
)

// Info represents information about a task (running or finished).
type Info struct {
	TaskID string `json:"id"`
	// RepoID is the connected-repo id this task ran against (see server.LegacyRepoID/requestContext.repoID
	// in internal/server -- uitask has no dependency on that package, so this is just a plain string here).
	RepoID       string                  `json:"repoId,omitempty"`
	StartTime    time.Time               `json:"startTime"`
	EndTime      *time.Time              `json:"endTime,omitempty"`
	Kind         string                  `json:"kind"` // Maintenance, Snapshot, Restore, etc.
	Description  string                  `json:"description"`
	Status       Status                  `json:"status"`
	ProgressInfo string                  `json:"progressInfo"`
	ErrorMessage string                  `json:"errorMessage,omitempty"`
	// CancelReason is set when the server itself canceled this task (not a user clicking Stop), e.g. because
	// storage stopped responding. Empty for a plain user cancellation. A non-empty CancelReason turns the
	// task's result into a failure (see Manager.completeTask) even if the task wound down through the same
	// graceful-cancel path a user Stop uses and returned no error of its own -- a user Stop is a deliberate,
	// successful stop; a reasoned cancellation is the server giving up, which should retry like any other
	// failure.
	CancelReason string `json:"cancelReason,omitempty"`
	Counters     map[string]CounterValue `json:"counters"`
	// FailedFiles is how many files a finished snapshot could not back up (from the task history).
	FailedFiles int `json:"failedFiles,omitempty"`
	// IgnoredFiles is how many of the failed files are hidden by ignore rules; FailedFiles does not count them.
	IgnoredFiles int               `json:"ignoredFiles,omitempty"`
	LogLines     []json.RawMessage `json:"-"`
	Error        error             `json:"-"`

	sequenceNumber int
}

// runningTaskInfo encapsulates running task.
type runningTaskInfo struct {
	Info

	maxLogMessages int // +checklocksignore

	mu sync.Mutex
	// +checklocks:mu
	taskCancel []context.CancelFunc
}

// CurrentTaskID implements the Controller interface.
func (t *runningTaskInfo) CurrentTaskID() string {
	return t.TaskID
}

// OnCancel implements the Controller interface.
func (t *runningTaskInfo) OnCancel(f context.CancelFunc) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.Status != StatusCanceling {
		t.taskCancel = append(t.taskCancel, f)
	} else {
		// already canceled, run the function immediately on a goroutine without holding a lock
		go f()
	}
}

func (t *runningTaskInfo) cancel(reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.Status == StatusRunning {
		t.Status = StatusCanceling
		t.CancelReason = reason

		for _, c := range t.taskCancel {
			// run cancellation functions on their own goroutines
			go c()
		}

		t.taskCancel = nil
	}
}

// ReportProgressInfo implements the Controller interface.
func (t *runningTaskInfo) ReportProgressInfo(pi string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.ProgressInfo = pi
}

// ReportCounters implements the Controller interface.
func (t *runningTaskInfo) ReportCounters(c map[string]CounterValue) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.Counters = maps.Clone(c)
}

// info returns a copy of task information while holding a lock.
func (t *runningTaskInfo) info() Info {
	t.mu.Lock()
	defer t.mu.Unlock()

	i := t.Info
	i.Counters = maps.Clone(i.Counters)

	return i
}

// those are JSON keys expected by the UI log viewer.
const (
	uiLogTimeKey    = "ts"
	uiLogModuleKey  = "mod"
	uiLogMessageKey = "msg"
	uiLogLevelKey   = "level"
)

func (t *runningTaskInfo) loggerForModule(module string) logging.Logger {
	return zap.New(
		zapcore.NewCore(
			zapcore.NewJSONEncoder(zapcore.EncoderConfig{
				TimeKey:        uiLogTimeKey,
				LevelKey:       uiLogLevelKey,
				NameKey:        uiLogModuleKey,
				MessageKey:     uiLogMessageKey,
				LineEnding:     zapcore.DefaultLineEnding,
				EncodeName:     zapcore.FullNameEncoder,
				EncodeLevel:    uiLevelEncoder,
				EncodeTime:     zapcore.EpochTimeEncoder,
				EncodeDuration: zapcore.StringDurationEncoder,
				EncodeCaller:   zapcore.ShortCallerEncoder,
				SkipLineEnding: true,
			}),
			t,
			zapcore.DebugLevel,
		),
	).Sugar().Named(module)
}

func uiLevelEncoder(l zapcore.Level, enc zapcore.PrimitiveArrayEncoder) {
	switch l {
	case zapcore.InfoLevel:
		enc.AppendInt(int(LogLevelInfo))
	case zapcore.WarnLevel:
		enc.AppendInt(int(LogLevelWarning))
	case zapcore.ErrorLevel:
		enc.AppendInt(int(LogLevelError))
	default:
		enc.AppendInt(int(LogLevelDebug))
	}
}

//nolint:gochecknoglobals
var containsFormatLogModule = []byte(`"` + uiLogModuleKey + `":"` + content.FormatLogModule + `"`)

func (t *runningTaskInfo) addLogEntry(le json.RawMessage) {
	// do not store noisy output from format log.
	// compare JSON bytes to avoid having to parse.
	if bytes.Contains(le, containsFormatLogModule) {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if t.Status.IsFinished() {
		return
	}

	t.LogLines = append(t.LogLines, le)
	if len(t.LogLines) > t.maxLogMessages {
		t.LogLines = t.LogLines[1:]
	}
}

func (t *runningTaskInfo) log() []json.RawMessage {
	t.mu.Lock()
	defer t.mu.Unlock()

	return append([]json.RawMessage(nil), t.LogLines...)
}

func (t *runningTaskInfo) Write(p []byte) (int, error) {
	n := len(p)

	p = append([]byte(nil), p...)

	t.addLogEntry(json.RawMessage(p))

	return n, nil
}

func (t *runningTaskInfo) Sync() error {
	return nil
}
