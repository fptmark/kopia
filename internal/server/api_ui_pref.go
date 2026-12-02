package server

import (
	"context"
	"encoding/json"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/serverapi"
)

// uiPreferencesStateKey is this blob's key in Options.LocalDB's local_state table.
const uiPreferencesStateKey = "ui_preferences"

func getUIPreferencesOrEmpty(s serverInterface) (serverapi.UIPreferences, error) {
	p := serverapi.UIPreferences{}

	db := s.getOptions().LocalDB
	if db == nil {
		return p, nil
	}

	stored, ok, err := db.GetState(uiPreferencesStateKey)
	if err != nil {
		return p, errors.Wrap(err, "unable to read UI preferences")
	}

	if !ok {
		return p, nil
	}

	if err := json.Unmarshal(stored, &p); err != nil {
		return p, errors.Wrap(err, "invalid UI preferences")
	}

	return p, nil
}

func handleGetUIPreferences(_ context.Context, rc requestContext) (any, *apiError) {
	p, err := getUIPreferencesOrEmpty(rc.srv)
	if err != nil {
		return nil, internalServerError(err)
	}

	return &p, nil
}

// mergeUIPreferences overlays the preferences a client sent on the stored ones. A setting the client did not send
// keeps its stored value: a page that was opened before a setting existed, or that was still loading, does not
// know about it and must not erase it.
func mergeUIPreferences(stored, sent []byte) ([]byte, error) {
	var in map[string]json.RawMessage
	if err := json.Unmarshal(sent, &in); err != nil {
		return nil, errors.Wrap(err, "malformed preferences")
	}

	out := map[string]json.RawMessage{}

	if len(stored) > 0 {
		// a damaged stored file is replaced by what was sent
		_ = json.Unmarshal(stored, &out)
		if out == nil {
			out = map[string]json.RawMessage{}
		}
	}

	for k, v := range in {
		out[k] = v
	}

	b, err := json.Marshal(out)

	return b, errors.Wrap(err, "unable to encode preferences")
}

func handleSetUIPreferences(_ context.Context, rc requestContext) (any, *apiError) {
	var p serverapi.UIPreferences

	// verify the JSON is valid by unmarshaling it
	if err := json.Unmarshal(rc.body, &p); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request")
	}

	db := rc.srv.getOptions().LocalDB
	if db == nil {
		return nil, internalServerError(errors.New("no local database configured"))
	}

	stored, _, err := db.GetState(uiPreferencesStateKey)
	if err != nil {
		return nil, internalServerError(err)
	}

	merged, err := mergeUIPreferences(stored, rc.body)
	if err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request")
	}

	if err := db.SetState(uiPreferencesStateKey, merged); err != nil {
		return nil, internalServerError(err)
	}

	return serverapi.Empty{}, nil
}
