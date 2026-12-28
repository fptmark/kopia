package cli

import (
	"context"
	"strings"

	"github.com/alecthomas/kingpin/v2"
	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/apiclient"
	"github.com/kopia/kopia/internal/serverapi"
)

// serverTargetFlag is the --repo flag of the server commands that act on one target's data. There is no default
// target: with the flag the command acts on that target, without it on every connected target (or, for a
// command that sets required, it refuses).
type serverTargetFlag struct {
	repo string
}

func (f *serverTargetFlag) setup(cmd *kingpin.CmdClause, required bool) {
	if required {
		cmd.Flag("repo", "Target (id or name) to act on").Required().StringVar(&f.repo)

		return
	}

	cmd.Flag("repo", "Target (id or name) to act on; without it every connected target").StringVar(&f.repo)
}

// selectTargets lists the targets the command is for: the one named by --repo, or every connected target.
func (f *serverTargetFlag) selectTargets(ctx context.Context, cli *apiclient.KopiaAPIClient) ([]serverapi.RegisteredRepoStatus, error) {
	all, err := serverapi.ListRepos(ctx, cli)
	if err != nil {
		return nil, errors.Wrap(err, "unable to list targets")
	}

	return pickTargets(all.Repos, f.repo)
}

// pickTargets applies --repo (an id or a name) to the server's targets.
func pickTargets(all []serverapi.RegisteredRepoStatus, repo string) ([]serverapi.RegisteredRepoStatus, error) {
	if repo == "" {
		var connected []serverapi.RegisteredRepoStatus

		for _, t := range all {
			if t.Connected {
				connected = append(connected, t)
			}
		}

		if len(connected) == 0 {
			return nil, errors.New("no target is connected")
		}

		return connected, nil
	}

	var byName []serverapi.RegisteredRepoStatus

	for _, t := range all {
		if t.ID == repo {
			return []serverapi.RegisteredRepoStatus{t}, nil
		}

		if t.DisplayName == repo {
			byName = append(byName, t)
		}
	}

	switch len(byName) {
	case 1:
		return byName, nil
	case 0:
		names := make([]string, 0, len(all))
		for _, t := range all {
			names = append(names, t.DisplayName+" ("+t.ID+")")
		}

		return nil, errors.Errorf("no target %q; the targets are: %v", repo, strings.Join(names, ", "))
	default:
		return nil, errors.Errorf("%d targets are named %q, use the id", len(byName), repo)
	}
}

// forEachTarget runs fn once for each selected target with a client bound to it. A failure on one target does
// not stop the others; it is reported against that target and the command fails at the end.
func (f *serverTargetFlag) forEachTarget(ctx context.Context, cli *apiclient.KopiaAPIClient, fn func(ctx context.Context, tcli *apiclient.KopiaAPIClient, target serverapi.RegisteredRepoStatus, several bool) error) error {
	targets, err := f.selectTargets(ctx, cli)
	if err != nil {
		return err
	}

	var failed []string

	for _, t := range targets {
		tcli := *cli
		tcli.RepoID = t.ID

		if err := fn(ctx, &tcli, t, len(targets) > 1); err != nil {
			if len(targets) == 1 {
				return err
			}

			log(ctx).Errorf("%v: %v", t.DisplayName, err)

			failed = append(failed, t.DisplayName)
		}
	}

	if len(failed) > 0 {
		return errors.Errorf("failed on: %v", strings.Join(failed, ", "))
	}

	return nil
}
