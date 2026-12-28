package cli

import (
	"context"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/repo/blob/throttling"
)

type commandServerThrottleGet struct {
	sf serverClientFlags
	tf serverTargetFlag

	ctg commonThrottleGet
}

func (c *commandServerThrottleGet) setup(svc appServices, parent commandParent) {
	cmd := parent.Command("get", "Get throttling parameters for a running server")
	c.sf.setup(svc, cmd)
	c.tf.setup(cmd, false)
	c.ctg.setup(svc, cmd)
	cmd.Action(svc.serverAction(&c.sf, c.run))
}

func (c *commandServerThrottleGet) run(ctx context.Context, cli *apiclient.KopiaAPIClient) error {
	return c.tf.forEachTarget(ctx, cli, func(ctx context.Context, tcli *apiclient.KopiaAPIClient, target serverapi.RegisteredRepoStatus, several bool) error {
		var limits throttling.Limits

		if err := tcli.Get(ctx, "control/throttle", nil, &limits); err != nil {
			return errors.Wrap(err, "unable to get current throttle")
		}

		if several {
			log(ctx).Infof("%v:", target.DisplayName)
		}

		return c.ctg.output(&limits)
	})
}
