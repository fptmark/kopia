package server_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/servertesting"
	"github.com/kopia/kopia/internal/testutil"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// TestSourcesUnassignKeepSnapshots covers multi-repo Stage 6's "unassign, keep snapshots" path: the
// source manager stops (no new snapshot is ever scheduled again), but its manifest and policy are left
// in place -- and, critically, a later resync must not resurrect it (that's retired_sources' job, proven
// directly against syncSourcesLocked elsewhere; here it's proven through the real unassign endpoint).
func TestSourcesUnassignKeepSnapshots(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	srvInfo := servertesting.StartServer(t, env, false)

	cli, err := apiclient.NewKopiaAPIClient(apiclient.Options{
		BaseURL:                             srvInfo.BaseURL,
		RepoID:                              servertesting.TestRepoID,
		TrustedServerCertificateFingerprint: srvInfo.TrustedServerCertificateFingerprint,
		Username:                            servertesting.TestUIUsername,
		Password:                            servertesting.TestUIPassword,
	})
	require.NoError(t, err)
	require.NoError(t, cli.FetchCSRFTokenForTesting(ctx))

	si := env.LocalPathSourceInfo(testutil.TempDirectory(t))

	require.NoError(t, cli.Post(ctx, "sources", &serverapi.CreateSnapshotSourceRequest{
		Path:   si.Path,
		Policy: &policy.Policy{},
	}, &serverapi.CreateSnapshotSourceResponse{}))

	sources, err := serverapi.ListSources(ctx, cli, nil)
	require.NoError(t, err)
	require.Len(t, sources.Sources, 1, "the source should be live before unassigning it")

	require.NoError(t, cli.Post(ctx, "sources/unassign", &serverapi.UnassignSourceRequest{
		Source:        si,
		KeepSnapshots: true,
	}, &serverapi.Empty{}))

	sources, err = serverapi.ListSources(ctx, cli, nil)
	require.NoError(t, err)
	require.Empty(t, sources.Sources, "the source manager must be gone immediately after unassign")

	pol, err := policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.NoError(t, err, "the policy must still exist -- keep-snapshots never touches data")
	require.NotNil(t, pol)

	// Re-assigning it must bring it back cleanly (and must not be blocked by the retired flag).
	require.NoError(t, cli.Post(ctx, "sources", &serverapi.CreateSnapshotSourceRequest{
		Path:   si.Path,
		Policy: &policy.Policy{},
	}, &serverapi.CreateSnapshotSourceResponse{}))

	sources, err = serverapi.ListSources(ctx, cli, nil)
	require.NoError(t, err)
	require.Len(t, sources.Sources, 1, "re-assigning an unassigned-but-kept source must work")
}

// TestSourcesUnassignDeleteSnapshots covers the other unassign outcome: every manifest and the policy
// are deleted outright, same as DeleteSnapshotsRequest.DeleteSourceAndPolicy (which this reuses via the
// shared deleteSourceDataAndPolicy helper).
func TestSourcesUnassignDeleteSnapshots(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	srvInfo := servertesting.StartServer(t, env, false)

	cli, err := apiclient.NewKopiaAPIClient(apiclient.Options{
		BaseURL:                             srvInfo.BaseURL,
		RepoID:                              servertesting.TestRepoID,
		TrustedServerCertificateFingerprint: srvInfo.TrustedServerCertificateFingerprint,
		Username:                            servertesting.TestUIUsername,
		Password:                            servertesting.TestUIPassword,
	})
	require.NoError(t, err)
	require.NoError(t, cli.FetchCSRFTokenForTesting(ctx))

	si := env.LocalPathSourceInfo(testutil.TempDirectory(t))

	require.NoError(t, cli.Post(ctx, "sources", &serverapi.CreateSnapshotSourceRequest{
		Path:   si.Path,
		Policy: &policy.Policy{},
	}, &serverapi.CreateSnapshotSourceResponse{}))

	require.NoError(t, cli.Post(ctx, "sources/unassign", &serverapi.UnassignSourceRequest{
		Source:        si,
		KeepSnapshots: false,
	}, &serverapi.Empty{}))

	sources, err := serverapi.ListSources(ctx, cli, nil)
	require.NoError(t, err)
	require.Empty(t, sources.Sources)

	_, err = policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.ErrorIs(t, err, policy.ErrPolicyNotFound, "the policy must be deleted, not just left in place")
}

// TestSourcesUnassignUnknownSourceErrors confirms unassigning a source that was never created returns
// the same "unknown source" error shape callers already get from handleDeleteSnapshots.
func TestSourcesUnassignUnknownSourceErrors(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	srvInfo := servertesting.StartServer(t, env, false)

	cli, err := apiclient.NewKopiaAPIClient(apiclient.Options{
		BaseURL:                             srvInfo.BaseURL,
		RepoID:                              servertesting.TestRepoID,
		TrustedServerCertificateFingerprint: srvInfo.TrustedServerCertificateFingerprint,
		Username:                            servertesting.TestUIUsername,
		Password:                            servertesting.TestUIPassword,
	})
	require.NoError(t, err)
	require.NoError(t, cli.FetchCSRFTokenForTesting(ctx))

	si := snapshot.SourceInfo{
		UserName: env.Repository.ClientOptions().Username,
		Host:     env.Repository.ClientOptions().Hostname,
		Path:     "/never/assigned",
	}

	err = cli.Post(ctx, "sources/unassign", &serverapi.UnassignSourceRequest{
		Source:        si,
		KeepSnapshots: true,
	}, &serverapi.Empty{})
	require.Error(t, err)

	var statusErr apiclient.HTTPStatusError
	require.ErrorAs(t, err, &statusErr)
	require.Equal(t, 400, statusErr.HTTPStatusCode, "matches handleDeleteSnapshots' own unknown-source status")
}
