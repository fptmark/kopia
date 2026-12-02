package cli

import (
	"context"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/serverapi"
)

// commandServerRepo is a pure noun-grouping command, mirroring commandServerThrottle: no flags or action
// of its own, just the "repo" sub-command feeding its three leaf commands.
type commandServerRepo struct {
	list   commandServerRepoList
	add    commandServerRepoAdd
	remove commandServerRepoRemove
}

func (c *commandServerRepo) setup(svc appServices, parent commandParent) {
	cmd := parent.Command("repo", "Manage the repositories a running server connects to.")
	c.list.setup(svc, cmd)
	c.add.setup(svc, cmd)
	c.remove.setup(svc, cmd)
}

type commandServerRepoList struct {
	sf  serverClientFlags
	jo  jsonOutput
	out textOutput
}

func (c *commandServerRepoList) setup(svc appServices, parent commandParent) {
	cmd := parent.Command("list", "List the repositories a running server knows about")
	c.sf.setup(svc, cmd)
	c.jo.setup(svc, cmd)
	c.out.setup(svc)
	cmd.Action(svc.serverAction(&c.sf, c.run))
}

func (c *commandServerRepoList) run(ctx context.Context, cli *apiclient.KopiaAPIClient) error {
	resp, err := serverapi.ListRepos(ctx, cli)
	if err != nil {
		return errors.Wrap(err, "unable to list repos")
	}

	var jl jsonList

	jl.begin(&c.jo)
	defer jl.end()

	for _, r := range resp.Repos {
		if c.jo.jsonOutput {
			jl.emit(r)
			continue
		}

		connected := "disconnected"
		if r.Connected {
			connected = "connected"
		}

		c.out.printStdout("%v\t%v\t%v\t%v\n", r.ID, r.DisplayName, r.ConfigFile, connected)
	}

	return nil
}

type commandServerRepoAdd struct {
	sf serverClientFlags

	id          string
	displayName string
	configFile  string
	password    string
}

func (c *commandServerRepoAdd) setup(svc appServices, parent commandParent) {
	cmd := parent.Command("add", "Register an already-existing repository.config with the server and connect it")
	cmd.Flag("id", "Repo id (letters, digits, '_' and '-' only)").Required().StringVar(&c.id)
	cmd.Flag("display-name", "Display name").StringVar(&c.displayName)
	cmd.Flag("repo-config-file", "Path to the repository's own repository.config").Required().ExistingFileVar(&c.configFile)
	cmd.Flag("repo-password", "The repo's password, if not already resolvable from this machine's keychain").PlaceHolder("PASSWORD").StringVar(&c.password)
	c.sf.setup(svc, cmd)
	cmd.Action(svc.serverAction(&c.sf, c.run))
}

func (c *commandServerRepoAdd) run(ctx context.Context, cli *apiclient.KopiaAPIClient) error {
	//nolint:wrapcheck
	return serverapi.AddRepo(ctx, cli, &serverapi.AddRepoRequest{
		ID:          c.id,
		DisplayName: c.displayName,
		ConfigFile:  c.configFile,
		Password:    c.password,
	})
}

type commandServerRepoRemove struct {
	sf serverClientFlags

	id string
}

func (c *commandServerRepoRemove) setup(svc appServices, parent commandParent) {
	cmd := parent.Command("remove", "Unregister and disconnect a repo. Never deletes its data.")
	cmd.Arg("id", "Repo id").Required().StringVar(&c.id)
	c.sf.setup(svc, cmd)
	cmd.Action(svc.serverAction(&c.sf, c.run))
}

func (c *commandServerRepoRemove) run(ctx context.Context, cli *apiclient.KopiaAPIClient) error {
	//nolint:wrapcheck
	return serverapi.RemoveRepo(ctx, cli, c.id)
}
