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
	// Targets lists the (source, repo) pairs that use this template.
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

// handlePolicyTemplatesPut stores one template's policy fields. Every pair using it follows at once.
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
