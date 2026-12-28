package cli_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/testutil"
	"github.com/kopia/kopia/tests/testenv"
)

// TestServerRepoRegistry covers multi-repo Stage 4 end to end: a fresh server migrates its single
// existing repo into the registry, "repo add" registers and connects a second one, "repo list" reports
// both, and "repo remove" unregisters one without touching its data or the other repo's own
// config/password -- the exact regression Server.disconnect's config-file fix targets.
func TestServerRepoRegistry(t *testing.T) {
	env := testenv.NewCLITest(t, testenv.RepoFormatNotImportant, testenv.NewInProcRunner(t))

	defaultConfigFile := filepath.Join(env.ConfigDir, ".kopia.config")
	env.RunAndExpectSuccess(t, "repo", "create", "filesystem", "--path", env.RepoDir, "--override-username=test-user", "--override-hostname=test-host")

	// a second, fully independent CLI environment (own config dir/file) for the second repo -- env's own
	// fixedArgs always inject --config-file, which kingpin refuses to let a second --config-file override.
	env2 := testenv.NewCLITest(t, testenv.RepoFormatNotImportant, testenv.NewInProcRunner(t))
	secondConfigFile := filepath.Join(env2.ConfigDir, ".kopia.config")
	env2.RunAndExpectSuccess(t, "repo", "create", "filesystem", "--path", env2.RepoDir, "--override-username=second-user", "--override-hostname=second-host")
	// env2 stays connected to its own repo throughout -- a repo isn't exclusive to one connection, and
	// repo.Disconnect deletes the config file outright, which would leave nothing at secondConfigFile for
	// "server repo add" below to open.

	var sp testutil.ServerParameters

	serverStarted := make(chan struct{})
	serverStopped := make(chan struct{})

	go func() {
		wait, _ := env.RunAndProcessStderr(t, sp.ProcessOutput,
			"server", "start", "--insecure", "--random-server-control-password", "--address=127.0.0.1:0",
			"--task-history-file", filepath.Join(env.ConfigDir, "kopia-server.db"))
		close(serverStarted)
		wait()
		close(serverStopped)
	}()

	select {
	case <-serverStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("server did not start in time")
	}

	ctl := []string{"--address", sp.BaseURL, "--server-control-password", sp.ServerControlPassword}

	// migration: the one pre-existing repo shows up already connected under a fresh id, seeded with a
	// placeholder display name derived from its config directory (never the literal string "Default" --
	// see placeholderDisplayName in command_server_start.go).
	var repos []serverapi.RegisteredRepoStatus
	testutil.MustParseJSONLines(t, env.RunAndExpectSuccess(t, append([]string{"server", "repo", "list", "--json"}, ctl...)...), &repos)
	require.Len(t, repos, 1)
	startupID := repos[0].ID
	require.NotEmpty(t, startupID)
	require.NotEqual(t, "default", startupID, "a new registry is seeded with a generated id, not a well-known one")
	require.Equal(t, serverapi.RegisteredRepoStatus{ID: startupID, DisplayName: filepath.Base(env.ConfigDir), ConfigFile: defaultConfigFile, Connected: true, StorageType: "filesystem", EffectiveStallTimeoutSeconds: 30}, repos[0])

	// add the second repo.
	env.RunAndExpectSuccess(t, append([]string{
		"server", "repo", "add",
		"--id", "second",
		"--display-name", "Second",
		"--repo-config-file", secondConfigFile,
		"--repo-password", testenv.TestRepoPassword,
	}, ctl...)...)

	testutil.MustParseJSONLines(t, env.RunAndExpectSuccess(t, append([]string{"server", "repo", "list", "--json"}, ctl...)...), &repos)
	require.ElementsMatch(t, []serverapi.RegisteredRepoStatus{
		{ID: startupID, DisplayName: filepath.Base(env.ConfigDir), ConfigFile: defaultConfigFile, Connected: true, StorageType: "filesystem", EffectiveStallTimeoutSeconds: 30},
		{ID: "second", DisplayName: "Second", ConfigFile: secondConfigFile, Connected: true, StorageType: "filesystem", EffectiveStallTimeoutSeconds: 30},
	}, repos)

	// remove the second repo -- must not touch its data, and must not disturb the first.
	env.RunAndExpectSuccess(t, append([]string{"server", "repo", "remove", "second"}, ctl...)...)

	testutil.MustParseJSONLines(t, env.RunAndExpectSuccess(t, append([]string{"server", "repo", "list", "--json"}, ctl...)...), &repos)
	require.Equal(t, []serverapi.RegisteredRepoStatus{
		{ID: startupID, DisplayName: filepath.Base(env.ConfigDir), ConfigFile: defaultConfigFile, Connected: true, StorageType: "filesystem", EffectiveStallTimeoutSeconds: 30},
	}, repos, "removing \"second\" must leave the first untouched and still connected")

	// the removed repo's own config/data must be intact -- connecting to it again (outside the server)
	// must still work, with its original password, proving disconnect() resolved ITS config file, not
	// "default"'s.
	env2.RunAndExpectSuccess(t, "repo", "connect", "filesystem", "--path", env2.RepoDir)
	env2.RunAndExpectSuccess(t, "repo", "disconnect")

	env.RunAndExpectSuccess(t, append([]string{"server", "shutdown"}, ctl...)...)

	select {
	case <-serverStopped:
	case <-time.After(15 * time.Second):
		t.Fatalf("server did not stop in time")
	}
}
