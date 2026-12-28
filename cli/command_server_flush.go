package cli

import (
	"context"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/serverapi"
)

type commandServerFlush struct {
	sf serverClientFlags
	tf serverTargetFlag
}

func (c *commandServerFlush) setup(svc appServices, parent commandParent) {
	cmd := parent.Command("flush", "Flush the state of Kopia server to persistent storage, etc.")
	c.sf.setup(svc, cmd)
	c.tf.setup(cmd, false)
	cmd.Action(svc.serverAction(&c.sf, c.run))
}

func (c *commandServerFlush) run(ctx context.Context, cli *apiclient.KopiaAPIClient) error {
	return c.tf.forEachTarget(ctx, cli, func(ctx context.Context, tcli *apiclient.KopiaAPIClient, _ serverapi.RegisteredRepoStatus, _ bool) error {
		//nolint:wrapcheck
		return tcli.Post(ctx, "control/flush", &serverapi.Empty{}, &serverapi.Empty{})
	})
}
