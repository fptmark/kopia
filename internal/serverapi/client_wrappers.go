package serverapi

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/repo/blob/throttling"
	"github.com/kopia/kopia/repo/manifest"
	"github.com/kopia/kopia/repo/object"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// CreateSnapshotSource creates snapshot source with a given path.
func CreateSnapshotSource(ctx context.Context, c *apiclient.KopiaAPIClient, req *CreateSnapshotSourceRequest) (*CreateSnapshotSourceResponse, error) {
	resp := &CreateSnapshotSourceResponse{}
	if err := c.Post(ctx, "sources", req, resp); err != nil {
		return nil, errors.Wrap(err, "CreateSnapshotSource")
	}

	return resp, nil
}

// Estimate starts snapshot estimation task for a given directory.
func Estimate(ctx context.Context, c *apiclient.KopiaAPIClient, req *EstimateRequest) (*uitask.Info, error) {
	resp := &uitask.Info{}
	if err := c.Post(ctx, "estimate", req, resp); err != nil {
		return nil, errors.Wrap(err, "Estimate")
	}

	return resp, nil
}

// Restore starts snapshot restore task for a given directory.
func Restore(ctx context.Context, c *apiclient.KopiaAPIClient, req *RestoreRequest) (*uitask.Info, error) {
	resp := &uitask.Info{}
	if err := c.Post(ctx, "restore", req, resp); err != nil {
		return nil, errors.Wrap(err, "Restore")
	}

	return resp, nil
}

// GetTask starts snapshot estimation task for a given directory.
func GetTask(ctx context.Context, c *apiclient.KopiaAPIClient, taskID string) (*uitask.Info, error) {
	resp := &uitask.Info{}
	if err := c.Get(ctx, "tasks/"+taskID, nil, resp); err != nil {
		return nil, errors.Wrap(err, "GetTask")
	}

	return resp, nil
}

// UploadSnapshots triggers snapshot upload on matching snapshots.
func UploadSnapshots(ctx context.Context, c *apiclient.KopiaAPIClient, match *snapshot.SourceInfo) (*MultipleSourceActionResponse, error) {
	resp := &MultipleSourceActionResponse{}
	if err := c.Post(ctx, "sources/upload"+matchSourceParameters(match), &Empty{}, resp); err != nil {
		return nil, errors.Wrap(err, "UploadSnapshots")
	}

	return resp, nil
}

// CancelUpload cancels snapshot upload on matching snapshots.
func CancelUpload(ctx context.Context, c *apiclient.KopiaAPIClient, match *snapshot.SourceInfo) (*MultipleSourceActionResponse, error) {
	resp := &MultipleSourceActionResponse{}
	if err := c.Post(ctx, "sources/cancel"+matchSourceParameters(match), &Empty{}, resp); err != nil {
		return nil, errors.Wrap(err, "CancelUpload")
	}

	return resp, nil
}

// ListRepos invokes the 'control/repos' API, listing every repo the server knows about. Uses the
// server-control auth scheme, like every other `kopia server ...` CLI command (status, pause, throttle).
func ListRepos(ctx context.Context, c *apiclient.KopiaAPIClient) (*ReposResponse, error) {
	resp := &ReposResponse{}
	if err := c.Get(ctx, "control/repos", nil, resp); err != nil {
		return nil, errors.Wrap(err, "ListRepos")
	}

	return resp, nil
}

// AddRepo invokes the 'control/repos' API, registering an already-existing repository.config with the
// server and connecting it.
func AddRepo(ctx context.Context, c *apiclient.KopiaAPIClient, req *AddRepoRequest) error {
	//nolint:wrapcheck
	return c.Post(ctx, "control/repos", req, &Empty{})
}

// RemoveRepo invokes the 'control/repos/{id}' DELETE API, unregistering and disconnecting a repo. Never
// touches that repo's data.
func RemoveRepo(ctx context.Context, c *apiclient.KopiaAPIClient, id string) error {
	//nolint:wrapcheck
	return c.Delete(ctx, "control/repos/"+url.PathEscape(id), nil, &Empty{}, &Empty{})
}

// CreateRepository invokes the 'repo/create' API.
func CreateRepository(ctx context.Context, c *apiclient.KopiaAPIClient, req *CreateRepositoryRequest) error {
	//nolint:wrapcheck
	return c.Post(ctx, "repo/create", req, &StatusResponse{})
}

// ConnectToRepository invokes the 'repo/connect' API.
func ConnectToRepository(ctx context.Context, c *apiclient.KopiaAPIClient, req *ConnectRepositoryRequest) error {
	//nolint:wrapcheck
	return c.Post(ctx, "repo/connect", req, &StatusResponse{})
}

// DisconnectFromRepository invokes the 'repo/disconnect' API.
func DisconnectFromRepository(ctx context.Context, c *apiclient.KopiaAPIClient) error {
	//nolint:wrapcheck
	return c.Post(ctx, "repo/disconnect", &Empty{}, &Empty{})
}

// Shutdown invokes the 'control/shutdown' API.
func Shutdown(ctx context.Context, c *apiclient.KopiaAPIClient) error {
	//nolint:wrapcheck
	return c.Post(ctx, "control/shutdown", &Empty{}, &Empty{})
}

// RepoStatus invokes the 'repo/status' API.
func RepoStatus(ctx context.Context, c *apiclient.KopiaAPIClient) (*StatusResponse, error) {
	resp := &StatusResponse{}
	if err := c.Get(ctx, "repo/status", nil, resp); err != nil {
		return nil, errors.Wrap(err, "Status")
	}

	return resp, nil
}

// Status invokes the 'control/status' API.
func Status(ctx context.Context, c *apiclient.KopiaAPIClient) (*StatusResponse, error) {
	resp := &StatusResponse{}
	if err := c.Get(ctx, "control/status", nil, resp); err != nil {
		return nil, errors.Wrap(err, "Status")
	}

	return resp, nil
}

// GetThrottlingLimits gets the throttling limits.
func GetThrottlingLimits(ctx context.Context, c *apiclient.KopiaAPIClient) (throttling.Limits, error) {
	resp := throttling.Limits{}
	if err := c.Get(ctx, "repo/throttle", nil, &resp); err != nil {
		return throttling.Limits{}, errors.Wrap(err, "throttling")
	}

	return resp, nil
}

// SetThrottlingLimits sets the throttling limits.
func SetThrottlingLimits(ctx context.Context, c *apiclient.KopiaAPIClient, l throttling.Limits) error {
	if err := c.Put(ctx, "repo/throttle", &l, &Empty{}); err != nil {
		return errors.Wrap(err, "throttling")
	}

	return nil
}

// ListSources lists the snapshot sources managed by the server.
func ListSources(ctx context.Context, c *apiclient.KopiaAPIClient, match *snapshot.SourceInfo) (*SourcesResponse, error) {
	resp := &SourcesResponse{}
	if err := c.Get(ctx, "sources"+matchSourceParameters(match), nil, resp); err != nil {
		return nil, errors.Wrap(err, "ListSources")
	}

	return resp, nil
}

// ListSnapshots lists the snapshots managed by the server for a given source source.
func ListSnapshots(ctx context.Context, c *apiclient.KopiaAPIClient, src snapshot.SourceInfo, all bool) (*SnapshotsResponse, error) {
	resp := &SnapshotsResponse{}

	u := "snapshots" + matchSourceParameters(&src)
	if all {
		u += "&all=1"
	}

	if err := c.Get(ctx, u, nil, resp); err != nil {
		return nil, errors.Wrap(err, "ListSnapshots")
	}

	return resp, nil
}

// SnapshotStorageStats returns the data each snapshot of a source added to the repository.
func SnapshotStorageStats(ctx context.Context, c *apiclient.KopiaAPIClient, src snapshot.SourceInfo) (*SnapshotStorageStatsResponse, error) {
	resp := &SnapshotStorageStatsResponse{}

	if err := c.Get(ctx, "snapshots/storage-stats"+matchSourceParameters(&src), nil, resp); err != nil {
		return nil, errors.Wrap(err, "SnapshotStorageStats")
	}

	return resp, nil
}

// SnapshotDiff lists what changed between two snapshots (by manifest ID) of one source.
func SnapshotDiff(ctx context.Context, c *apiclient.KopiaAPIClient, from, to manifest.ID) (*SnapshotDiffResponse, error) {
	resp := &SnapshotDiffResponse{}

	if err := c.Get(ctx, "snapshots/diff?from="+string(from)+"&to="+string(to), nil, resp); err != nil {
		return nil, errors.Wrap(err, "SnapshotDiff")
	}

	return resp, nil
}

// ListPolicies lists the policies managed by the server for a given target filter.
func ListPolicies(ctx context.Context, c *apiclient.KopiaAPIClient, match *snapshot.SourceInfo) (*PoliciesResponse, error) {
	resp := &PoliciesResponse{}
	if err := c.Get(ctx, "policies"+matchSourceParameters(match), nil, resp); err != nil {
		return nil, errors.Wrap(err, "ListPolicies")
	}

	return resp, nil
}

func policyTargetURLParameters(si snapshot.SourceInfo) string {
	return fmt.Sprintf("userName=%v&host=%v&path=%v", si.UserName, si.Host, si.Path)
}

// SetPolicy sets the policy.
func SetPolicy(ctx context.Context, c *apiclient.KopiaAPIClient, si snapshot.SourceInfo, pol *policy.Policy) error {
	resp := &Empty{}
	if err := c.Put(ctx, "policy?"+policyTargetURLParameters(si), pol, resp); err != nil {
		return errors.Wrap(err, "SetPolicy")
	}

	return nil
}

// ResolvePolicy resolves the policy.
func ResolvePolicy(ctx context.Context, c *apiclient.KopiaAPIClient, si snapshot.SourceInfo, req *ResolvePolicyRequest) (*ResolvePolicyResponse, error) {
	resp := &ResolvePolicyResponse{}

	if err := c.Post(ctx, "policy/resolve?"+policyTargetURLParameters(si), req, resp); err != nil {
		return nil, errors.Wrap(err, "ResolvePolicy")
	}

	return resp, nil
}

// ListTasks lists the tasks.
func ListTasks(ctx context.Context, c *apiclient.KopiaAPIClient) (*TaskListResponse, error) {
	resp := &TaskListResponse{}
	if err := c.Get(ctx, "tasks", nil, resp); err != nil {
		return nil, errors.Wrap(err, "ListTasks")
	}

	return resp, nil
}

// UpcomingTasks returns the next scheduled snapshots and verifies across every source, soonest first.
func UpcomingTasks(ctx context.Context, c *apiclient.KopiaAPIClient, limit int) (*UpcomingTasksResponse, error) {
	resp := &UpcomingTasksResponse{}

	u := "tasks/upcoming"
	if limit > 0 {
		u += fmt.Sprintf("?limit=%v", limit)
	}

	if err := c.Get(ctx, u, nil, resp); err != nil {
		return nil, errors.Wrap(err, "UpcomingTasks")
	}

	return resp, nil
}

// GetObject returns the object payload.
func GetObject(ctx context.Context, c *apiclient.KopiaAPIClient, objectID string) ([]byte, error) {
	var b []byte

	if err := c.Get(ctx, "objects/"+objectID, object.ErrObjectNotFound, &b); err != nil {
		return nil, errors.Wrap(err, "GetObject")
	}

	return b, nil
}

func matchSourceParameters(match *snapshot.SourceInfo) string {
	if match == nil {
		return ""
	}

	var clauses []string
	if v := match.Host; v != "" {
		clauses = append(clauses, "host="+v)
	}

	if v := match.UserName; v != "" {
		clauses = append(clauses, "username="+v)
	}

	if v := match.Path; v != "" {
		clauses = append(clauses, "path="+v)
	}

	if len(clauses) == 0 {
		return ""
	}

	return "?" + strings.Join(clauses, "&")
}
