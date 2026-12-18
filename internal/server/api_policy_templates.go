package server

import (
	"context"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
)

type generateSTResponse struct {
	RuleChanges  []exclusionChange `json:"ruleChanges"`
	PolicyFields []string          `json:"policyFields"`
}

// handlePolicyTemplatesGenerate seeds (or re-seeds) one (source, target) pair's real policy by combining
// its Global template, the source's own Source template, and the target's own Target template -- Backup
// Rules via srv.generateSTRules, native policy fields via srv.GenerateSTPolicy -- most specific wins per
// pattern/field, each tagged with which template it came from. Safe to call again on an
// already-generated pair: both engines replace exactly what they themselves contributed last time with
// each template's current content, rather than duplicating or leaving stale rows/fields behind.
func handlePolicyTemplatesGenerate(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	src := rules.NormalizeSource(rc.queryParam("source"))
	if src == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, "source is required")
	}

	ruleChanges, err := srv.generateSTRules(ctx, rc.rep, src, rc.repoID)
	if err != nil {
		return nil, internalServerError(err)
	}

	fields, err := srv.GenerateSTPolicy(ctx, rc.rep, src, rc.repoID)
	if err != nil {
		return nil, internalServerError(err)
	}

	return &generateSTResponse{RuleChanges: ruleChanges, PolicyFields: fields}, nil
}
