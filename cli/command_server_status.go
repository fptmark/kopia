package cli

import (
	"context"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/serverapi"
)

type commandServerStatus struct {
	sf serverClientFlags
	tf serverTargetFlag

	out textOutput

	remote bool
}

func (c *commandServerStatus) setup(svc appServices, parent commandParent) {
	cmd := parent.Command("status", "Status of Kopia server")

	cmd.Flag("remote", "Show remote sources").BoolVar(&c.remote)

	c.sf.setup(svc, cmd)
	c.tf.setup(cmd, false)
	c.out.setup(svc)

	cmd.Action(svc.serverAction(&c.sf, c.runServerStatus))
}

func (c *commandServerStatus) runServerStatus(ctx context.Context, cli *apiclient.KopiaAPIClient) error {
	return c.tf.forEachTarget(ctx, cli, func(ctx context.Context, tcli *apiclient.KopiaAPIClient, target serverapi.RegisteredRepoStatus, several bool) error {
		var status serverapi.SourcesResponse
		if err := tcli.Get(ctx, "control/sources", nil, &status); err != nil {
			return errors.Wrap(err, "unable to list sources")
		}

		if several {
			c.out.printStdout("%v:\n", target.DisplayName)
		}

		for _, src := range status.Sources {
			if src.Status == "REMOTE" && !c.remote {
				continue
			}

			c.out.printStdout("%v: %v\n", src.Status, src.Source)
		}

		return nil
	})
}
