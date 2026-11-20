package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/exclusion"
	"github.com/kopia/kopia/internal/ignoreerr"
)

func TestRulesOverlapRedundantWhenSameMechanismReaches(t *testing.T) {
	s := rulesStatusServer(t)
	ctx := context.Background()

	_, _, err := s.exclusions.Add(exclusion.Rule{Source: "/Users/me", Pattern: "/Lib/"})
	require.NoError(t, err)

	out, apiErr := handleRulesOverlap(ctx, rcFor(s, http.MethodPost, "/", `{
		"source":"/Users/me","pattern":"/Lib/Apps","mechanism":"exclude"
	}`, nil))
	require.Nil(t, apiErr)

	resp := out.(*rulesOverlapResponse)
	require.Len(t, resp.Redundant, 1)
	require.Equal(t, "/Lib/", resp.Redundant[0].Pattern)
	require.Empty(t, resp.Inert)
	require.Empty(t, resp.MakesRedundant)
	require.Empty(t, resp.WouldMakeInert)
}

func TestRulesOverlapIgnoreRedundancyRespectsKind(t *testing.T) {
	s := rulesStatusServer(t)
	ctx := context.Background()

	_, err := s.ignored.Add(ignoreerr.Rule{Source: "/Users/me", Pattern: "/Lib/", Kind: "permission"})
	require.NoError(t, err)

	// same kind as the broader rule: redundant
	out, apiErr := handleRulesOverlap(ctx, rcFor(s, http.MethodPost, "/", `{
		"source":"/Users/me","pattern":"/Lib/Apps","mechanism":"ignore","kind":"permission"
	}`, nil))
	require.Nil(t, apiErr)
	require.Len(t, out.(*rulesOverlapResponse).Redundant, 1)

	// a different kind of error isn't covered by the broader rule, so it's not redundant
	out, apiErr = handleRulesOverlap(ctx, rcFor(s, http.MethodPost, "/", `{
		"source":"/Users/me","pattern":"/Lib/Apps","mechanism":"ignore","kind":"missing"
	}`, nil))
	require.Nil(t, apiErr)
	require.Empty(t, out.(*rulesOverlapResponse).Redundant)
}

func TestRulesOverlapExcludeMakesIgnoreInertNotTheOtherWayAround(t *testing.T) {
	s := rulesStatusServer(t)
	ctx := context.Background()

	_, _, err := s.exclusions.Add(exclusion.Rule{Source: "/Users/me", Pattern: "/Lib/"})
	require.NoError(t, err)

	// an Ignore rule under an existing broader Exclude is inert, not blocked
	out, apiErr := handleRulesOverlap(ctx, rcFor(s, http.MethodPost, "/", `{
		"source":"/Users/me","pattern":"/Lib/App/x","mechanism":"ignore"
	}`, nil))
	require.Nil(t, apiErr)
	resp := out.(*rulesOverlapResponse)
	require.Empty(t, resp.Redundant)
	require.Len(t, resp.Inert, 1)
	require.Equal(t, "/Lib/", resp.Inert[0].Pattern)

	// the reverse never flags: a broader Ignore rule doesn't make a narrower Exclude pointless
	s2 := rulesStatusServer(t)
	_, err = s2.ignored.Add(ignoreerr.Rule{Source: "/Users/me", Pattern: "/Lib/"})
	require.NoError(t, err)

	out, apiErr = handleRulesOverlap(ctx, rcFor(s2, http.MethodPost, "/", `{
		"source":"/Users/me","pattern":"/Lib/App/x","mechanism":"exclude"
	}`, nil))
	require.Nil(t, apiErr)
	resp = out.(*rulesOverlapResponse)
	require.Empty(t, resp.Redundant)
	require.Empty(t, resp.Inert)
}

func TestRulesOverlapHidesMirrorsRedundantAndInert(t *testing.T) {
	s := rulesStatusServer(t)
	ctx := context.Background()

	_, _, err := s.exclusions.Add(exclusion.Rule{Source: "/Users/me", Pattern: "/Lib/Apps"})
	require.NoError(t, err)
	_, err = s.ignored.Add(ignoreerr.Rule{Source: "/Users/me", Pattern: "/Lib/App/x"})
	require.NoError(t, err)

	// adding a broader Exclude would make the narrower Exclude rule redundant, and the Ignore rule inert
	out, apiErr := handleRulesOverlap(ctx, rcFor(s, http.MethodPost, "/", `{
		"source":"/Users/me","pattern":"/Lib/","mechanism":"exclude"
	}`, nil))
	require.Nil(t, apiErr)
	resp := out.(*rulesOverlapResponse)
	require.Len(t, resp.MakesRedundant, 1)
	require.Equal(t, "/Lib/Apps", resp.MakesRedundant[0].Pattern)
	require.Len(t, resp.WouldMakeInert, 1)
	require.Equal(t, "/Lib/App/x", resp.WouldMakeInert[0].Pattern)
}

func TestRulesOverlapExcludeIDDropsItsOwnRuleFromComparison(t *testing.T) {
	s := rulesStatusServer(t)
	ctx := context.Background()

	r, _, err := s.exclusions.Add(exclusion.Rule{Source: "/Users/me", Pattern: "/Lib/Apps"})
	require.NoError(t, err)

	// editing the rule to its own unchanged pattern must not flag against itself
	out, apiErr := handleRulesOverlap(ctx, rcFor(s, http.MethodPost, "/", `{
		"source":"/Users/me","pattern":"/Lib/Apps","mechanism":"exclude","excludeId":"`+r.ID+`"
	}`, nil))
	require.Nil(t, apiErr)
	resp := out.(*rulesOverlapResponse)
	require.Empty(t, resp.Redundant)
	require.Empty(t, resp.MakesRedundant)
}

func TestRulesOverlapRejectsBadRequests(t *testing.T) {
	s := rulesStatusServer(t)
	ctx := context.Background()

	_, apiErr := handleRulesOverlap(ctx, rcFor(s, http.MethodPost, "/", `{"source":"/Users/me","pattern":"/x","mechanism":"bogus"}`, nil))
	require.NotNil(t, apiErr)

	_, apiErr = handleRulesOverlap(ctx, rcFor(s, http.MethodPost, "/", `{"source":"/Users/me","pattern":"!bad","mechanism":"exclude"}`, nil))
	require.NotNil(t, apiErr)

	_, apiErr = handleRulesOverlap(ctx, rcFor(s, http.MethodPost, "/", `nope`, nil))
	require.NotNil(t, apiErr)
}
