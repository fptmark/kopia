package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/notifyhub"
	"github.com/kopia/kopia/internal/taskstore"
)

func notificationServer(t *testing.T) *Server {
	t.Helper()

	dir := t.TempDir()
	hist, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { hist.Close() }) //nolint:errcheck

	require.NoError(t, hist.AddRepo(taskstore.RegisteredRepo{ID: testRepoID, DisplayName: "Test", ConfigFile: filepath.Join(dir, "repository.config")}))

	s := &Server{options: Options{LocalStateDir: t.TempDir(), TaskHistory: hist, LocalDB: hist}}
	s.setupNotifications(context.Background())
	require.NotNil(t, s.notifyHub)

	return s
}

// rcFor mirrors captureRequestContext's own {repoID} resolution (falls back to testRepoID when the
// route has no repoID var, same as every real request), so a handler reading rc.repoID sees what
// production would.
func rcFor(s *Server, method, target, body string, vars map[string]string) requestContext {
	req := httptest.NewRequest(method, target, nil)
	req = mux.SetURLVars(req, vars)

	id := vars["repoID"]
	if id == "" {
		id = testRepoID
	}

	return requestContext{srv: s, req: req, body: []byte(body), repoID: id}
}

type fakeSender struct{ got []string }

func (f *fakeSender) Send(_ context.Context, d notifyhub.Destination, title, _ string) error {
	f.got = append(f.got, d.ID+":"+title)
	return nil
}

func TestNotificationDestinationsRoundTripAndValidation(t *testing.T) {
	s := notificationServer(t)
	ctx := context.Background()

	out, apiErr := handleNotificationDestinationsGet(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	require.Nil(t, apiErr)
	require.Len(t, out.(notificationDestinations).Destinations, 1, "the default This Mac destination")

	body := `{"repeatSeconds":21600,"destinations":[{"id":"a","type":"imessage","name":"Me","target":"+1 555 0100","failures":["failed","skipped"],"notifyOnSuccess":false,"digest":{"freq":"weekly","weekday":2,"time":"07:30"}}]}`
	_, apiErr = handleNotificationDestinationsPut(ctx, rcFor(s, http.MethodPut, "/", body, nil))
	require.Nil(t, apiErr)

	out, _ = handleNotificationDestinationsGet(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	b, _ := json.Marshal(out)
	require.JSONEq(t, `{"smtp":{},`+body[1:], string(b))

	for _, bad := range []string{
		`{"destinations":[{"id":"a","type":"fax","name":"x"}]}`,
		`{"destinations":[{"id":"a","type":"imessage","name":"x"}]}`,
		`{"destinations":[{"id":"a","type":"mac","name":"x","failures":[],"digest":{"freq":"hourly"}}]}`,
		`{"destinations":[{"id":"a","type":"mac","name":"x","failures":["done"],"digest":{"freq":"off"}}]}`,
		`{"repeatSeconds":2592001,"destinations":[]}`,
		`{"repeatSeconds":-1,"destinations":[]}`,
		`{"repeatSeconds":30,"destinations":[]}`,
		`not json`,
	} {
		_, apiErr = handleNotificationDestinationsPut(ctx, rcFor(s, http.MethodPut, "/", bad, nil))
		require.NotNil(t, apiErr, bad)
	}

	out, _ = handleNotificationDestinationsGet(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	require.Len(t, out.(notificationDestinations).Destinations, 1, "a rejected save changes nothing")

	// deleting the last destination is allowed and stays deleted
	_, apiErr = handleNotificationDestinationsPut(ctx, rcFor(s, http.MethodPut, "/", `{"destinations":[]}`, nil))
	require.Nil(t, apiErr)
	out, _ = handleNotificationDestinationsGet(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	require.Empty(t, out.(notificationDestinations).Destinations)
}

func TestNotificationTestAndLogAndPreview(t *testing.T) {
	s := notificationServer(t)
	ctx := context.Background()
	f := &fakeSender{}
	s.notifyHub.Providers = map[string]notifyhub.Provider{notifyhub.TypeMac: f, notifyhub.TypeIMessage: f}

	_, apiErr := handleNotificationDestinationTest(ctx, rcFor(s, http.MethodPost, "/", "", map[string]string{"id": "mac"}))
	require.Nil(t, apiErr)
	require.Equal(t, []string{"mac:Backup test message"}, f.got)

	_, apiErr = handleNotificationDestinationTest(ctx, rcFor(s, http.MethodPost, "/", "", map[string]string{"id": "nope"}))
	require.NotNil(t, apiErr)

	// the send was recorded; the hub's record call is synchronous for tests
	time.Sleep(10 * time.Millisecond)

	out, apiErr := handleNotificationLog(ctx, rcFor(s, http.MethodGet, "/?limit=5", "", nil))
	require.Nil(t, apiErr)
	log := out.([]taskstore.NotificationEntry)
	require.Len(t, log, 1)
	require.Equal(t, "test", log[0].Event)

	out, apiErr = handleNotificationPreview(ctx, rcFor(s, http.MethodGet, "/?destination=mac", "", nil))
	require.Nil(t, apiErr)

	titles := []string{}
	for _, m := range out.(notificationPreview).Immediate {
		titles = append(titles, m.Title)
	}

	require.Contains(t, titles, "Snapshot failed")
	require.Contains(t, titles, "Files skipped")
	require.NotContains(t, titles, "Backup server is not running", "the watchdog does not exist yet")

	require.Nil(t, out.(notificationPreview).Summary, "no periodic summary for a destination that does not get one")

	_, apiErr = handleNotificationPreview(ctx, rcFor(s, http.MethodGet, "/?destination=zzz", "", nil))
	require.NotNil(t, apiErr)

	// a destination with a daily summary previews it from real data
	body := `{"destinations":[{"id":"d","type":"mac","name":"d","failures":[],"digest":{"freq":"daily","time":"08:00"}}]}`
	_, apiErr = handleNotificationDestinationsPut(ctx, rcFor(s, http.MethodPut, "/", body, nil))
	require.Nil(t, apiErr)

	out, apiErr = handleNotificationPreview(ctx, rcFor(s, http.MethodGet, "/?destination=d", "", nil))
	require.Nil(t, apiErr)
	require.NotNil(t, out.(notificationPreview).Summary)
	require.Equal(t, "Backup summary, last 24 hours", out.(notificationPreview).Summary.Title)
	require.Empty(t, out.(notificationPreview).Immediate)
}

func TestNotificationSMTPTestChecksTheServerNotADestination(t *testing.T) {
	s := notificationServer(t)
	ctx := context.Background()
	f := &fakeSender{}
	s.notifyHub.Providers[notifyhub.TypeEmail] = f

	_, apiErr := handleNotificationSMTPTest(ctx, rcFor(s, http.MethodPost, "/", "", nil))
	require.NotNil(t, apiErr, "no SMTP server configured yet")

	body := `{"smtp":{"server":"smtp.example.com","port":587,"from":"backups@example.com"},"destinations":[]}`
	_, apiErr = handleNotificationDestinationsPut(ctx, rcFor(s, http.MethodPut, "/", body, nil))
	require.Nil(t, apiErr)

	_, apiErr = handleNotificationSMTPTest(ctx, rcFor(s, http.MethodPost, "/", "", nil))
	require.Nil(t, apiErr)
	require.Equal(t, []string{notifyhub.SMTPTestDestinationID + ":Backup test message"}, f.got)
}

func TestAnEmailDestinationIsSavedWithItsSMTPSettings(t *testing.T) {
	s := notificationServer(t)
	body := `{"repeatSeconds":43200,"smtp":{"server":"smtp.example.com","port":587,"from":"backups@example.com"},"destinations":[{"id":"e","type":"email","name":"Email","target":"me@gmail.com","from":"me@work.example","failures":["failed"],"notifyOnSuccess":false,"digest":{"freq":"weekly","time":"08:00"}}]}`

	_, apiErr := handleNotificationDestinationsPut(context.Background(), rcFor(s, http.MethodPut, "/", body, nil))
	require.Nil(t, apiErr)

	out, _ := handleNotificationDestinationsGet(context.Background(), rcFor(s, http.MethodGet, "/", "", nil))
	b, _ := json.Marshal(out)
	require.JSONEq(t, body, string(b))

	bad := `{"smtp":{"server":"smtp.example.com","port":587,"from":"backups@example.com"},"destinations":[{"id":"e","type":"email","name":"Email","target":"nobody","failures":[],"digest":{"freq":"off"}}]}`
	_, apiErr = handleNotificationDestinationsPut(context.Background(), rcFor(s, http.MethodPut, "/", bad, nil))
	require.NotNil(t, apiErr, "an email destination needs a real address")

	// saving a destination with no SMTP configured at all is allowed -- it only fails where it is used
	// (Test, a real send), not here, so editing one destination is never blocked by another's missing setup.
	noSMTP := `{"destinations":[{"id":"e","type":"email","name":"Email","target":"me@gmail.com","failures":[],"digest":{"freq":"off"}}]}`
	_, apiErr = handleNotificationDestinationsPut(context.Background(), rcFor(s, http.MethodPut, "/", noSMTP, nil))
	require.Nil(t, apiErr)
}

func TestRepeatPeriodDefaultsToTwelveHoursAndIsKeptWhenNotSent(t *testing.T) {
	s := notificationServer(t)
	ctx := context.Background()

	out, _ := handleNotificationDestinationsGet(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	require.Equal(t, 12*3600, out.(notificationDestinations).RepeatSeconds)

	_, apiErr := handleNotificationDestinationsPut(ctx, rcFor(s, http.MethodPut, "/", `{"repeatSeconds":86400,"destinations":[]}`, nil))
	require.Nil(t, apiErr)

	// an older page that does not know the setting must not reset it
	_, apiErr = handleNotificationDestinationsPut(ctx, rcFor(s, http.MethodPut, "/", `{"destinations":[]}`, nil))
	require.Nil(t, apiErr)

	out, _ = handleNotificationDestinationsGet(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	require.Equal(t, 86400, out.(notificationDestinations).RepeatSeconds)
}
