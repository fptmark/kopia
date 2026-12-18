package server

import (
	"context"
	"encoding/json"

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

type propagateTemplateRequest struct {
	// Level is "global", "source" or "target"; Key is "" for global, a source path for source, or a repo
	// id for target -- the same (level, key) a template is addressed by everywhere else (see
	// rules.ApplyTemplate's own doc comment).
	Level string `json:"level"`
	Key   string `json:"key"`
}

// validateTemplateLevel checks (level, key) the same way rules.ApplyTemplate does, so a bad request is
// rejected here rather than silently finding zero affected pairs.
func validateTemplateLevel(level, key string) *apiError {
	switch level {
	case rules.TemplateGlobal:
		if key != "" {
			return requestError(serverapi.ErrorMalformedRequest, "a global template has no key")
		}
	case rules.TemplateSource, rules.TemplateTarget:
		if key == "" {
			return requestError(serverapi.ErrorMalformedRequest, "key is required for a source or target template")
		}
	default:
		return requestError(serverapi.ErrorMalformedRequest, "level must be global, source or target")
	}

	return nil
}

// handlePolicyTemplatesPropagate pushes one template's current content out to every concrete
// (source, target) pair that has ever generated from it, in one call -- the counterpart to Generate
// (which seeds one pair from all three levels at once): this re-applies a single changed level everywhere
// it already landed, via srv.PropagateTemplate.
func handlePolicyTemplatesPropagate(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req propagateTemplateRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	if apiErr := validateTemplateLevel(req.Level, req.Key); apiErr != nil {
		return nil, apiErr
	}

	results, err := srv.PropagateTemplate(ctx, req.Level, req.Key)
	if err != nil {
		return nil, internalServerError(err)
	}

	return map[string]any{"results": results}, nil
}
