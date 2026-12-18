package server

import (
	"context"
	"encoding/json"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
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

type templatePairID struct {
	Source string `json:"source"`
	RepoID string `json:"repoId"`
}

type templateResponse struct {
	Policy *policy.Policy `json:"policy"`
	// Targets lists the (source, repo) pairs a propagate of this template would update right now.
	Targets []templatePairID `json:"targets"`
}

// templateFromQuery reads and checks the (level, key) a template is addressed by.
func templateFromQuery(rc requestContext) (level, key string, apiErr *apiError) {
	level, key = rc.queryParam("level"), rc.queryParam("key")
	if apiErr := validateTemplateLevel(level, key); apiErr != nil {
		return "", "", apiErr
	}

	if level == rules.TemplateSource {
		key = rules.NormalizeSource(key)
	}

	return level, key, nil
}

func handlePolicyTemplatesGet(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	level, key, apiErr := templateFromQuery(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	db := srv.options.LocalDB
	if db == nil {
		return nil, internalServerError(errors.New("no local database"))
	}

	pol, err := loadPolicyTemplate(db, taskstore.PolicyTemplateLevel(level), key)
	if err != nil {
		return nil, internalServerError(err)
	}

	targets, err := srv.propagationTargets(level, key)
	if err != nil {
		return nil, internalServerError(err)
	}

	out := &templateResponse{Policy: pol, Targets: []templatePairID{}}

	for _, t := range targets {
		out.Targets = append(out.Targets, templatePairID{Source: t.Source.Path, RepoID: t.RepoID})
	}

	return out, nil
}

// handlePolicyTemplatesPut stores one template's policy fields. Nothing changes on any target until it is
// propagated.
func handlePolicyTemplatesPut(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	level, key, apiErr := templateFromQuery(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	db := srv.options.LocalDB
	if db == nil {
		return nil, internalServerError(errors.New("no local database"))
	}

	var pol policy.Policy
	if err := json.Unmarshal(rc.body, &pol); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	pol.Labels = nil
	pol.FilesPolicy.IgnoreRules = nil // those are Backup Rules

	// Source and Target templates end up on path policies, which Kopia holds to stricter rules than global
	si := policy.GlobalPolicySourceInfo
	if level != rules.TemplateGlobal {
		si = snapshot.SourceInfo{Host: "template", UserName: "template", Path: "/"}
	}

	if err := policy.ValidatePolicy(si, &pol); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
	}

	data, err := json.Marshal(&pol)
	if err != nil {
		return nil, internalServerError(err)
	}

	if err := db.SetPolicyTemplate(taskstore.PolicyTemplateLevel(level), key, data, time.Now()); err != nil {
		return nil, internalServerError(err)
	}

	return &serverapi.Empty{}, nil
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

	if req.Level == rules.TemplateSource {
		req.Key = rules.NormalizeSource(req.Key)
	}

	results, err := srv.PropagateTemplate(ctx, req.Level, req.Key)
	if err != nil {
		return nil, internalServerError(err)
	}

	return map[string]any{"results": results}, nil
}
