package cli

import (
	"context"
	"net/url"
	"path/filepath"

	"github.com/alecthomas/kingpin/v2"
	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/serverapi"
)

// commandServerSourceManagerAction encapsulates common logic for all commands
// that operate on snapshot sources managed by the server and can be used to
// act upon them one-by-one or all at the same time.
type commandServerSourceManagerAction struct {
	sf serverClientFlags
	tf serverTargetFlag

	source string
	all    bool

	out textOutput
}

func (c *commandServerSourceManagerAction) setup(svc appServices, cmd *kingpin.CmdClause) {
	cmd.Flag("all", "All paths managed by server").BoolVar(&c.all)
	cmd.Arg("source", "Source path managed by server").StringVar(&c.source)

	c.sf.setup(svc, cmd)
	c.tf.setup(cmd, false)
	c.out.setup(svc)
}

func (c *commandServerSourceManagerAction) triggerActionOnMatchingSources(ctx context.Context, cli *apiclient.KopiaAPIClient, path string) error {
	uv := url.Values{}

	if !c.all {
		if c.source == "" {
			return errors.New("must specify source or --all")
		}

		absPath, err := filepath.Abs(c.source)
		if err != nil {
			return errors.Wrap(err, "unable to determine absolute path")
		}

		uv.Set("path", absPath)
	}

	return c.tf.forEachTarget(ctx, cli, func(ctx context.Context, tcli *apiclient.KopiaAPIClient, target serverapi.RegisteredRepoStatus, several bool) error {
		var resp serverapi.MultipleSourceActionResponse

		if err := tcli.Post(ctx, path+"?"+uv.Encode(), &serverapi.Empty{}, &resp); err != nil {
			return errors.Wrapf(err, "server returned error")
		}

		prefix := ""
		if several {
			prefix = target.DisplayName + ": "
		}

		for src, resp := range resp.Sources {
			if resp.Success {
				log(ctx).Infof("Success %s%v", prefix, src)
			} else {
				log(ctx).Warnf("Failed %s%v", prefix, src)
			}
		}

		return nil
	})
}
