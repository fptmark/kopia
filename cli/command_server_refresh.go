package cli

import (
	"context"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/serverapi"
)

type commandServerRefresh struct {
	sf serverClientFlags
	tf serverTargetFlag
}

func (c *commandServerRefresh) setup(svc appServices, parent commandParent) {
	cmd := parent.Command("refresh", "Refresh the cache in Kopia server to observe new sources, etc.")
	c.sf.setup(svc, cmd)
	c.tf.setup(cmd, false)
	cmd.Action(svc.serverAction(&c.sf, c.run))
}

func (c *commandServerRefresh) run(ctx context.Context, cli *apiclient.KopiaAPIClient) error {
	return c.tf.forEachTarget(ctx, cli, func(ctx context.Context, tcli *apiclient.KopiaAPIClient, _ serverapi.RegisteredRepoStatus, _ bool) error {
		//nolint:wrapcheck
		return tcli.Post(ctx, "control/refresh", &serverapi.Empty{}, &serverapi.Empty{})
	})
}
