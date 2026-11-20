package server

import (
	"context"
	"encoding/json"

	"github.com/kopia/kopia/internal/exclusion"
	"github.com/kopia/kopia/internal/serverapi"
)

const maxRulesStatusPaths = 2000

type rulesStatusPathRequest struct {
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
}

type rulesStatusRequest struct {
	Source string                   `json:"source"`
	Paths  []rulesStatusPathRequest `json:"paths"`
}

// ruleStatus is one object's current handling: whether Exclude and/or Ignore errors cover it, the pattern
// and rule ids behind each side, and whether that coverage is an exact rule for this one object (safe to
// cleanly remove) or a broader one that also covers others (see internal/exclusion.Store.Covering and
// internal/ignoreerr.Store.Covering, which this just reports side by side).
type ruleStatus struct {
	Path           string   `json:"path"`
	Excluded       bool     `json:"excluded"`
	ExcludePattern string   `json:"excludePattern,omitempty"`
	ExcludeRuleIDs []string `json:"excludeRuleIds,omitempty"`
	ExcludeExact   bool     `json:"excludeExact,omitempty"`
	Ignored        bool     `json:"ignored"`
	IgnoreRuleIDs  []string `json:"ignoreRuleIds,omitempty"`
	IgnoreExact    bool     `json:"ignoreExact,omitempty"`
}

type rulesStatusResponse struct {
	Statuses []ruleStatus `json:"statuses"`
}

// handleRulesStatus reports, for each of a batch of absolute paths under one source, whether an Exclude
// rule or an Ignore-errors rule (or both) already covers it, for the per-object handling control -- the one
// place that reads both stores together. Each path carries its own isDir (the caller -- a browse or search
// row -- already knows this), since a directory and a same-named file can match differently.
func handleRulesStatus(ctx context.Context, rc requestContext) (any, *apiError) {
	var req rulesStatusRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	src := exclusion.NormalizeSource(req.Source)
	if src == "" || len(req.Paths) > maxRulesStatusPaths {
		return nil, requestError(serverapi.ErrorMalformedRequest, "a source and up to 2000 paths are required")
	}

	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, requestError(serverapi.ErrorNotConnected, "not connected")
	}

	if srv.exclusions != nil {
		if err := srv.ensureExclusionsImported(ctx, rc.repoID, rc.rep); err != nil {
			return nil, internalServerError(err)
		}
	}

	out := &rulesStatusResponse{Statuses: make([]ruleStatus, len(req.Paths))}

	for i, pr := range req.Paths {
		st := ruleStatus{Path: pr.Path}

		if srv.exclusions != nil {
			if pattern, ids, exact, ok := srv.exclusions.Covering(src, pr.Path, pr.IsDir); ok {
				st.Excluded, st.ExcludePattern, st.ExcludeRuleIDs, st.ExcludeExact = true, pattern, ids, exact
			}
		}

		// ignoreerr.Rule.Covers takes a path already relative to source, unlike exclusion.Store.Covering
		// above (which strips the prefix itself) -- see internal/ignoreerr's other callers (Matches),
		// which have always taken relative paths.
		if srv.ignored != nil {
			if rel, ok := exclusion.RelativeToSource(src, pr.Path); ok {
				if ids, exact, ok := srv.ignored.Covering(src, rel, pr.IsDir); ok {
					st.Ignored, st.IgnoreRuleIDs, st.IgnoreExact = true, ids, exact
				}
			}
		}

		out.Statuses[i] = st
	}

	return out, nil
}
