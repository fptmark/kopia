package server

import (
	"context"
	"encoding/json"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
)

type pairTemplateState struct {
	rules.TemplateRef
	Exists  bool `json:"exists"`
	Applied bool `json:"applied"`
}

type fieldOrigin struct {
	Level string `json:"level"`
	Key   string `json:"key"`
}

type pairResponse struct {
	Source string `json:"source"`
	RepoID string `json:"repoId"`
	// Templates are the three a pair can use, with whether each exists and whether this pair uses it.
	Templates []pairTemplateState `json:"templates"`
	// FieldOrigins says which template set each native policy field a template wrote.
	FieldOrigins map[string]fieldOrigin `json:"fieldOrigins"`
}

type pairTemplatesRequest struct {
	Source    string              `json:"source"`
	Templates []rules.TemplateRef `json:"templates"`
}

// handlePolicyPairGet describes one (source, target) pair: which templates it can use and does use, and
// where each native policy field it holds came from.
func handlePolicyPairGet(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	src := rules.NormalizeSource(rc.queryParam("source"))
	if src == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, "source is required")
	}

	out := &pairResponse{Source: src, RepoID: rc.repoID, Templates: []pairTemplateState{}, FieldOrigins: map[string]fieldOrigin{}}
	applied := srv.rules.AppliedTemplates(src, rc.repoID)

	for _, ref := range pairCandidates(src, rc.repoID) {
		exists, err := srv.templateExists(ref)
		if err != nil {
			return nil, internalServerError(err)
		}

		out.Templates = append(out.Templates, pairTemplateState{TemplateRef: ref, Exists: exists, Applied: containsRef(applied, ref)})
	}

	if db := srv.options.LocalDB; db != nil {
		origins, err := db.PolicyFieldSources(rc.repoID, src)
		if err != nil {
			return nil, internalServerError(err)
		}

		for _, o := range origins {
			out.FieldOrigins[o.Field] = fieldOrigin{Level: string(o.TemplateLevel), Key: o.TemplateKey}
		}
	}

	return out, nil
}

func validateRefs(refs []rules.TemplateRef) *apiError {
	for _, r := range refs {
		if err := rules.ValidateTemplateRef(r); err != nil {
			return requestError(serverapi.ErrorMalformedRequest, err.Error())
		}
	}

	return nil
}

// handlePolicyPairSetTemplates makes a pair use exactly the templates listed: others are added, ones
// left out are taken off, each taking its rules and native fields with it.
func handlePolicyPairSetTemplates(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req pairTemplatesRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	req.Source = rules.NormalizeSource(req.Source)
	if req.Source == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, "source is required")
	}

	if apiErr := validateRefs(req.Templates); apiErr != nil {
		return nil, apiErr
	}

	res, err := srv.setPairTemplates(ctx, rc.rep, req.Source, rc.repoID, req.Templates)
	if err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
	}

	return res, nil
}

// handlePolicyPairPropagate re-applies the named templates (or every one the pair uses) to this one pair.
func handlePolicyPairPropagate(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req pairTemplatesRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	req.Source = rules.NormalizeSource(req.Source)
	if req.Source == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, "source is required")
	}

	if apiErr := validateRefs(req.Templates); apiErr != nil {
		return nil, apiErr
	}

	res, err := srv.reapplyPairTemplates(ctx, rc.rep, req.Source, rc.repoID, req.Templates)
	if err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
	}

	return res, nil
}

type pairListEntry struct {
	Source    string              `json:"source"`
	RepoID    string              `json:"repoId"`
	Templates []rules.TemplateRef `json:"templates"`
}

// handlePolicyPairsList lists every (source, target) pair that uses at least one template.
func handlePolicyPairsList(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	out := []pairListEntry{}

	for _, p := range srv.rules.AppliedPairs() {
		out = append(out, pairListEntry{Source: p.Source, RepoID: p.RepoID, Templates: p.Templates})
	}

	return map[string]any{"pairs": out}, nil
}

// handlePolicyTemplatesList lists every template that exists, and the pairs using each.
func handlePolicyTemplatesList(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	out, err := srv.listTemplates()
	if err != nil {
		return nil, internalServerError(err)
	}

	return map[string]any{"templates": out}, nil
}

// handlePolicyTemplatesCreate creates a Source or Target template: empty, or -- with copyFrom, the key of another
// template of the same level -- a copy of that template's settings and rules.
func handlePolicyTemplatesCreate(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	level, key, apiErr := templateFromQuery(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	if level == rules.TemplateGlobal {
		return nil, requestError(serverapi.ErrorMalformedRequest, "the Global template always exists")
	}

	db := srv.options.LocalDB
	if db == nil {
		return nil, internalServerError(errors.New("no local database"))
	}

	ref := rules.TemplateRef{Level: level, Key: key}

	if exists, err := srv.templateExists(ref); err != nil {
		return nil, internalServerError(err)
	} else if exists {
		return nil, requestError(serverapi.ErrorMalformedRequest, "that template already exists")
	}

	if level == rules.TemplateTarget {
		if _, ok, err := db.GetRepo(key); err != nil {
			return nil, internalServerError(err)
		} else if !ok {
			return nil, requestError(serverapi.ErrorNotFound, "no such target")
		}
	}

	policyJSON := []byte("{}")

	var copyRef *rules.TemplateRef

	if from := rc.queryParam("copyFrom"); from != "" {
		if level == rules.TemplateSource {
			from = rules.NormalizeSource(from)
		}

		fromRef := rules.TemplateRef{Level: level, Key: from}

		if exists, err := srv.templateExists(fromRef); err != nil {
			return nil, internalServerError(err)
		} else if !exists {
			return nil, requestError(serverapi.ErrorNotFound, "the template to copy from does not exist")
		}

		if t, ok, err := db.GetPolicyTemplate(taskstore.PolicyTemplateLevel(level), from); err != nil {
			return nil, internalServerError(err)
		} else if ok {
			policyJSON = t.PolicyJSON
		}

		copyRef = &fromRef
	}

	if err := db.SetPolicyTemplate(taskstore.PolicyTemplateLevel(level), key, policyJSON, time.Now()); err != nil {
		return nil, internalServerError(err)
	}

	if copyRef != nil {
		if _, err := srv.rules.CopyTemplateRules(*copyRef, ref); err != nil {
			return nil, internalServerError(err)
		}
	}

	return &serverapi.Empty{}, nil
}

// handlePolicyTemplatesDelete removes a Source or Target template, taking it off every pair that uses it.
func handlePolicyTemplatesDelete(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	level, key, apiErr := templateFromQuery(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	if level == rules.TemplateGlobal {
		return nil, requestError(serverapi.ErrorMalformedRequest, "the Global template cannot be removed")
	}

	n, err := srv.removeTemplate(ctx, rules.TemplateRef{Level: level, Key: key})
	if err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
	}

	return map[string]any{"pairsUpdated": n}, nil
}
