package server

import (
	"context"
	"encoding/json"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
)

// ignoredErrorRule is a rule as shown in the UI, with what it hides now.
type ignoredErrorRule struct {
	rules.Rule

	Expired bool `json:"expired"`
	// Hides is how many errors of the newest snapshot of each source the rule hides now.
	Hides int `json:"hides"`
}

type ignoredErrorsResponse struct {
	Rules []ignoredErrorRule `json:"rules"`
}

type ignoredErrorRequest struct {
	Source  string `json:"source"`
	Pattern string `json:"pattern"`
	Kind    string `json:"kind"`
	// ExpiresDays is how long the rule lasts; 0 is for ever.
	ExpiresDays int `json:"expiresDays"`
}

const maxIgnoreDays = 3650

func rulesStore(rc requestContext) (*rules.Store, *apiError) {
	if srv, ok := rc.srv.(*Server); ok && srv.rules != nil {
		return srv.rules, nil
	}

	return nil, requestError(serverapi.ErrorNotConnected, "rules are not set up")
}

func handleIgnoredErrorsList(_ context.Context, rc requestContext) (any, *apiError) {
	store, apiErr := rulesStore(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	now := clock.Now()
	out := ignoredErrorsResponse{Rules: []ignoredErrorRule{}}

	var latest []rules.Failure

	var sources []string

	// the rules are shared by every target, so what they hide is counted over all of them
	opts := rc.srv.getOptions()

	if h := opts.TaskHistory; h != nil {
		for _, id := range rc.srv.knownRepoIDs() {
			errs, err := h.LatestSnapshotErrors(id)
			if err != nil {
				continue
			}

			for _, e := range errs {
				latest = append(latest, rules.Failure{Path: e.Path, Error: e.Error})
				sources = append(sources, sourcePath(e.Source))
			}
		}
	}

	for _, r := range store.Rules() {
		if r.EffectiveType() != rules.RuleIgnore {
			continue
		}

		row := ignoredErrorRule{Rule: r, Expired: r.Expired(now)}

		for i, f := range latest {
			if r.Matches(sources[i], f.Path, f.Error, now) {
				row.Hides++
			}
		}

		out.Rules = append(out.Rules, row)
	}

	return out, nil
}

func handleIgnoredErrorsAdd(_ context.Context, rc requestContext) (any, *apiError) {
	store, apiErr := rulesStore(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req ignoredErrorRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	if req.ExpiresDays < 0 || req.ExpiresDays > maxIgnoreDays {
		return nil, requestError(serverapi.ErrorMalformedRequest, "invalid expiry")
	}

	r := rules.Rule{Source: req.Source, Type: rules.RuleIgnore, Pattern: req.Pattern, Kind: rules.ErrorKind(req.Kind)}

	if req.ExpiresDays > 0 {
		t := clock.Now().AddDate(0, 0, req.ExpiresDays)
		r.Expires = &t
	}

	added, _, err := store.Add(r)
	if err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
	}

	return added, nil
}

func handleIgnoredErrorsEdit(_ context.Context, rc requestContext) (any, *apiError) {
	store, apiErr := rulesStore(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req ignoredErrorRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	if req.ExpiresDays < 0 || req.ExpiresDays > maxIgnoreDays {
		return nil, requestError(serverapi.ErrorMalformedRequest, "invalid expiry")
	}

	rule, ok, err := store.Edit(rc.muxVar("id"), req.Pattern, rules.RuleIgnore, rules.ErrorKind(req.Kind), req.ExpiresDays)
	if err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
	}

	if !ok {
		return nil, notFoundError("rule not found")
	}

	return rule, nil
}

func handleIgnoredErrorsRemove(_ context.Context, rc requestContext) (any, *apiError) {
	store, apiErr := rulesStore(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	_, ok, err := store.Remove(rc.muxVar("id"))
	if err != nil {
		return nil, internalServerError(err)
	}

	if !ok {
		return nil, notFoundError("rule not found")
	}

	return &serverapi.Empty{}, nil
}
