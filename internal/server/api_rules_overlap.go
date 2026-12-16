package server

import (
	"context"
	"encoding/json"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
)

// Mechanisms a pattern can belong to, for the overlap preflight -- not used anywhere a rule is stored, only
// to say which store a candidate came from and what a reach between two of them should mean.
const (
	mechanismExclude = "exclude"
	mechanismIgnore  = "ignore"
)

type rulesOverlapRequest struct {
	Source    string `json:"source"`
	Pattern   string `json:"pattern"`
	Mechanism string `json:"mechanism"`
	Kind      string `json:"kind,omitempty"`
	// ExcludeID drops one rule from the comparison pool -- the Edit flow's own rule, so an unchanged
	// pattern never flags against itself.
	ExcludeID string `json:"excludeId,omitempty"`
}

// overlapRule is one existing rule named in a rulesOverlapResponse, carrying enough to show and offer to
// remove it.
type overlapRule struct {
	ID        string `json:"id"`
	Pattern   string `json:"pattern"`
	Mechanism string `json:"mechanism"`
	Kind      string `json:"kind,omitempty"`
	Source    string `json:"source"`
}

type rulesOverlapResponse struct {
	// Redundant: an existing rule of the same mechanism already reaches the candidate -- adding/editing
	// to this pattern does nothing new.
	Redundant []overlapRule `json:"redundant"`
	// Inert: an existing Exclude rule already reaches the candidate, and the candidate is an Ignore rule
	// -- it would never fire, since the object is never read. Not blocking: informational.
	Inert []overlapRule `json:"inert"`
	// MakesRedundant: the candidate, if saved, would reach an existing rule of the same mechanism, making
	// that one do nothing from then on.
	MakesRedundant []overlapRule `json:"makesRedundant"`
	// WouldMakeInert: the candidate is an Exclude rule that would reach an existing Ignore rule, making it
	// go inert from then on.
	WouldMakeInert []overlapRule `json:"wouldMakeInert"`
}

// kindCompatible reports whether an Ignore rule with broaderKind would also hide whatever one with
// narrowerKind hides -- true when broaderKind is empty (any kind) or the two agree.
func kindCompatible(broaderKind, narrowerKind string) bool {
	return broaderKind == "" || broaderKind == narrowerKind
}

// handleRulesOverlap answers, for a candidate pattern about to be added or edited on one mechanism, which
// existing rules (of either mechanism) already make it redundant or inert, and which existing rules it
// would itself make redundant or inert. The pattern-reach test itself (rules.Overlap) never looks at
// mechanism; only the classification below does, because Exclude and Ignore errors are not symmetric --
// Exclude stops a read from ever happening, so it always wins over Ignore, never the other way around.
func handleRulesOverlap(_ context.Context, rc requestContext) (any, *apiError) {
	var req rulesOverlapRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	if req.Mechanism != mechanismExclude && req.Mechanism != mechanismIgnore {
		return nil, requestError(serverapi.ErrorMalformedRequest, "mechanism must be exclude or ignore")
	}

	if _, err := rules.NewMatcher(req.Pattern); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
	}

	src := rules.NormalizeSource(req.Source)

	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, requestError(serverapi.ErrorNotConnected, "not connected")
	}

	byID := map[string]overlapRule{}

	var pool []rules.OverlapCandidate

	if srv.rules != nil {
		now := clock.Now()

		// Global/Source levels only -- this preflight predates Target overrides, which are out of its
		// scope (a Target row's reach is restricted to its one repo, not comparable to a Global/Source
		// pattern's reach across every repo).
		for _, r := range srv.rules.Rules() {
			if r.ID == req.ExcludeID || r.RepoID != "" || (r.Source != "" && r.Source != src) {
				continue
			}

			if r.EffectiveType() == rules.RuleIgnore {
				if r.Expired(now) {
					continue
				}

				byID[r.ID] = overlapRule{ID: r.ID, Pattern: r.Pattern, Mechanism: mechanismIgnore, Kind: string(r.Kind), Source: r.Source}
			} else {
				byID[r.ID] = overlapRule{ID: r.ID, Pattern: r.Pattern, Mechanism: mechanismExclude, Source: r.Source}
			}

			pool = append(pool, rules.OverlapCandidate{ID: r.ID, Pattern: r.Pattern})
		}
	}

	hiddenBy, hides := rules.Overlap(req.Pattern, pool)

	out := &rulesOverlapResponse{
		Redundant:      []overlapRule{},
		Inert:          []overlapRule{},
		MakesRedundant: []overlapRule{},
		WouldMakeInert: []overlapRule{},
	}

	for _, c := range hiddenBy {
		o := byID[c.ID]

		switch {
		case o.Mechanism == req.Mechanism:
			if o.Mechanism == mechanismIgnore && !kindCompatible(o.Kind, req.Kind) {
				continue
			}

			out.Redundant = append(out.Redundant, o)
		case o.Mechanism == mechanismExclude && req.Mechanism == mechanismIgnore:
			out.Inert = append(out.Inert, o)
		}
	}

	for _, c := range hides {
		o := byID[c.ID]

		switch {
		case o.Mechanism == req.Mechanism:
			if o.Mechanism == mechanismIgnore && !kindCompatible(req.Kind, o.Kind) {
				continue
			}

			out.MakesRedundant = append(out.MakesRedundant, o)
		case req.Mechanism == mechanismExclude && o.Mechanism == mechanismIgnore:
			out.WouldMakeInert = append(out.WouldMakeInert, o)
		}
	}

	return out, nil
}
