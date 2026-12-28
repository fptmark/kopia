package server_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/servertesting"
	"github.com/kopia/kopia/internal/testutil"
	"github.com/kopia/kopia/repo/compression"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

func TestPolicies(t *testing.T) {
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

	dir0 := testutil.TempDirectory(t)
	si0 := env.LocalPathSourceInfo(dir0)

	dir1 := testutil.TempDirectory(t)
	si1 := env.LocalPathSourceInfo(dir1)

	dir2 := filepath.Join(dir1, "subdir1")
	si2 := env.LocalPathSourceInfo(dir2)

	dir3 := filepath.Join(dir2, "subdir2")
	si3 := env.LocalPathSourceInfo(dir3)

	dir4 := filepath.Join(dir3, "subdir3")
	si4 := env.LocalPathSourceInfo(dir4)

	mustSetPolicy(t, cli, si1, &policy.Policy{
		CompressionPolicy: policy.CompressionPolicy{
			CompressorName: "some-compressor",
		},
	})

	mustSetPolicy(t, cli, si2, &policy.Policy{
		CompressionPolicy: policy.CompressionPolicy{
			NeverCompress: []string{"a", "b"},
		},
		SchedulingPolicy: policy.SchedulingPolicy{
			IntervalSeconds: 60,
		},
	})

	mustSetPolicy(t, cli, si3, &policy.Policy{
		CompressionPolicy: policy.CompressionPolicy{
			CompressorName: "some-compressor3",
		},
	})

	cases := []struct {
		si                              snapshot.SourceInfo
		updates                         *policy.Policy
		wantCompressorName              compression.Name
		wantCompressorNameSource        snapshot.SourceInfo
		wantNeverCompress               []string
		wantNeverCompressSource         snapshot.SourceInfo
		wantUpcomingSnapshotTimesLength int
		wantSchedulingError             string
	}{
		{
			si:                       si0,
			wantCompressorName:       compression.Name("none"),
			wantNeverCompress:        nil,
			wantCompressorNameSource: policy.GlobalPolicySourceInfo,
			wantNeverCompressSource:  policy.GlobalPolicySourceInfo,
		},
		{
			si:                       si1,
			wantCompressorName:       compression.Name("some-compressor"),
			wantNeverCompress:        nil,
			wantCompressorNameSource: si1,
			wantNeverCompressSource:  policy.GlobalPolicySourceInfo,
		},
		{
			si:                       si1,
			wantCompressorName:       compression.Name("some-compressor-updated"),
			wantNeverCompress:        nil,
			wantCompressorNameSource: si1,
			wantNeverCompressSource:  policy.GlobalPolicySourceInfo,
			updates: &policy.Policy{
				CompressionPolicy: policy.CompressionPolicy{
					CompressorName: "some-compressor-updated",
				},
			},
		},
		{
			si:                              si2,
			wantCompressorName:              compression.Name("some-compressor"), // inherited
			wantNeverCompress:               []string{"a", "b"},
			wantCompressorNameSource:        si1,
			wantNeverCompressSource:         si2,
			wantUpcomingSnapshotTimesLength: 3,
		},
		{
			si:                              si3,
			wantCompressorName:              compression.Name("some-compressor3"),
			wantNeverCompress:               []string{"a", "b"},
			wantCompressorNameSource:        si3,
			wantNeverCompressSource:         si2,
			wantUpcomingSnapshotTimesLength: 3,
		},
		{
			si:                              si4,
			wantCompressorName:              compression.Name("some-compressor3"),
			wantNeverCompress:               []string{"a", "b"},
			wantCompressorNameSource:        si3,
			wantNeverCompressSource:         si2,
			wantUpcomingSnapshotTimesLength: 3,
		},
		{
			si:                       si4,
			wantCompressorName:       compression.Name("some-compressor-updated"),
			wantNeverCompress:        []string{"a", "b"},
			wantCompressorNameSource: si4,
			wantNeverCompressSource:  si2,
			updates: &policy.Policy{
				CompressionPolicy: policy.CompressionPolicy{
					CompressorName: "some-compressor-updated",
				},
			},
			wantUpcomingSnapshotTimesLength: 3,
		},
		{
			si:                       si0,
			wantCompressorName:       compression.Name("none"),
			wantNeverCompress:        nil,
			wantCompressorNameSource: policy.GlobalPolicySourceInfo,
			wantNeverCompressSource:  policy.GlobalPolicySourceInfo,
			updates: &policy.Policy{
				SchedulingPolicy: policy.SchedulingPolicy{
					Cron: []string{"invalid"},
				},
			},
			wantSchedulingError: "invalid cron expression \"invalid\"",
		},
	}

	for i, tc := range cases {
		t.Run(fmt.Sprintf("case-%v", i), func(t *testing.T) {
			res, err2 := serverapi.ResolvePolicy(ctx, cli, tc.si, &serverapi.ResolvePolicyRequest{
				Updates:                  tc.updates,
				NumUpcomingSnapshotTimes: 3,
			})
			require.NoError(t, err2)
			require.Equal(t, tc.wantCompressorName, res.Effective.CompressionPolicy.CompressorName)
			require.Equal(t, tc.wantNeverCompress, res.Effective.CompressionPolicy.NeverCompress)
			require.Equal(t, tc.wantCompressorNameSource, res.Definition.CompressionPolicy.CompressorName)
			require.Equal(t, tc.wantNeverCompressSource, res.Definition.CompressionPolicy.NeverCompress)
			require.Len(t, res.UpcomingSnapshotTimes, tc.wantUpcomingSnapshotTimesLength)
			require.Equal(t, tc.wantSchedulingError, res.SchedulingError)

			for j, ust := range res.UpcomingSnapshotTimes {
				require.Equal(t, ust.Truncate(60*time.Second), ust)

				if j > 0 {
					require.Equal(t, 60*time.Second, ust.Sub(res.UpcomingSnapshotTimes[j-1]))
				}
			}
		})
	}
}

func TestPolicyResolveVerifyScheduling(t *testing.T) {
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

	dir := testutil.TempDirectory(t)
	si := env.LocalPathSourceInfo(dir)

	// unconfigured: no verify schedule, same as no snapshot schedule
	res, err := serverapi.ResolvePolicy(ctx, cli, si, &serverapi.ResolvePolicyRequest{NumUpcomingSnapshotTimes: 3})
	require.NoError(t, err)
	require.Empty(t, res.UpcomingVerifyTimes)
	require.Empty(t, res.VerifySchedulingError)

	// a daily interval, independent of (and not requiring) a snapshot schedule
	mustSetPolicy(t, cli, si, &policy.Policy{
		VerifySchedulingPolicy: policy.VerifySchedulingPolicy{
			SchedulingPolicy: policy.SchedulingPolicy{IntervalSeconds: 60},
			Mode:             policy.VerifyModeSample,
			Percent:          25,
		},
	})

	res, err = serverapi.ResolvePolicy(ctx, cli, si, &serverapi.ResolvePolicyRequest{NumUpcomingSnapshotTimes: 3})
	require.NoError(t, err)
	require.Empty(t, res.UpcomingSnapshotTimes, "setting a verify schedule does not imply a snapshot schedule")
	require.Len(t, res.UpcomingVerifyTimes, 3)
	require.Equal(t, policy.VerifyModeSample, res.Effective.VerifySchedulingPolicy.Mode)
	require.InDelta(t, 25, res.Effective.VerifySchedulingPolicy.Percent, 0.01)

	for j, vt := range res.UpcomingVerifyTimes {
		require.Equal(t, vt.Truncate(60*time.Second), vt)

		if j > 0 {
			require.Equal(t, 60*time.Second, vt.Sub(res.UpcomingVerifyTimes[j-1]))
		}
	}

	// an invalid verify schedule reports its own error, separate from the snapshot one
	res, err = serverapi.ResolvePolicy(ctx, cli, si, &serverapi.ResolvePolicyRequest{
		Updates: &policy.Policy{
			VerifySchedulingPolicy: policy.VerifySchedulingPolicy{Mode: "bogus"},
		},
	})
	require.NoError(t, err)
	require.Contains(t, res.VerifySchedulingError, "bogus")
	require.Empty(t, res.SchedulingError)
}

// The three validators behind handlePolicyResolve's live preview (SchedulingError/VerifySchedulingError)
// were never actually called on the save path -- a policy they'd flag saved successfully anyway. This
// confirms PUT now rejects exactly what ValidatePolicy already knows is invalid or worthless.
func TestPolicyPutRejectsInvalidPolicy(t *testing.T) {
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

	dir := testutil.TempDirectory(t)
	si := env.LocalPathSourceInfo(dir)
	maxParallel := policy.OptionalInt(2)

	cases := []struct {
		name string
		si   snapshot.SourceInfo
		pol  *policy.Policy
	}{
		{
			name: "manual combined with an interval",
			si:   si,
			pol:  &policy.Policy{SchedulingPolicy: policy.SchedulingPolicy{Manual: true, IntervalSeconds: 3600}},
		},
		{
			name: "after-snapshot verify percent set while mode is full",
			si:   si,
			pol: &policy.Policy{SchedulingPolicy: policy.SchedulingPolicy{
				AfterSnapshotVerify:        policy.AfterSnapshotVerifyFull,
				AfterSnapshotVerifyPercent: 50,
			}},
		},
		{
			name: "verify percent set while mode is full",
			si:   si,
			pol: &policy.Policy{VerifySchedulingPolicy: policy.VerifySchedulingPolicy{
				Mode:    policy.VerifyModeFull,
				Percent: 50,
			}},
		},
		{
			name: "max parallel snapshots on a per-path policy",
			si:   si,
			pol:  &policy.Policy{UploadPolicy: policy.UploadPolicy{MaxParallelSnapshots: &maxParallel}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := serverapi.SetPolicy(ctx, cli, tc.si, tc.pol)
			require.Error(t, err)
		})
	}

	// the same max-parallel-snapshots field is valid once it targets the global policy instead of a path
	require.NoError(t, serverapi.SetPolicy(ctx, cli, policy.GlobalPolicySourceInfo, &policy.Policy{
		UploadPolicy: policy.UploadPolicy{MaxParallelSnapshots: &maxParallel},
	}))
}

// Reproduces the GUI's "When" picker scenario end to end: the global policy has a repeating interval,
// and this source picks times of day instead. The source's choice should win outright, not combine with
// the inherited interval.
func TestPolicyResolveScheduleChoiceWinsOverParent(t *testing.T) {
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

	dir := testutil.TempDirectory(t)
	si := env.LocalPathSourceInfo(dir)

	mustSetPolicy(t, cli, policy.GlobalPolicySourceInfo, &policy.Policy{
		SchedulingPolicy: policy.SchedulingPolicy{IntervalSeconds: 3600},
	})

	res, err := serverapi.ResolvePolicy(ctx, cli, si, &serverapi.ResolvePolicyRequest{
		Updates: &policy.Policy{
			SchedulingPolicy: policy.SchedulingPolicy{TimesOfDay: []policy.TimeOfDay{{Hour: 9, Minute: 30}}},
		},
		NumUpcomingSnapshotTimes: 3,
	})
	require.NoError(t, err)
	require.Equal(t, []policy.TimeOfDay{{Hour: 9, Minute: 30}}, res.Effective.SchedulingPolicy.TimesOfDay)
	require.Zero(t, res.Effective.SchedulingPolicy.IntervalSeconds, "the global interval must not also apply")
	require.Len(t, res.UpcomingSnapshotTimes, 3)

	// once a day at 9:30, not hourly -- checked by wall-clock time of day, not by the elapsed gap:
	// a DST transition makes one real day 23 or 25 hours, so "exactly 24h apart" is not a safe check
	// here even for a correct schedule.
	for _, ust := range res.UpcomingSnapshotTimes {
		local := ust.Local()
		require.Equal(t, 9, local.Hour())
		require.Equal(t, 30, local.Minute())
	}
}
