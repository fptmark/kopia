package notifyhub_test

import (
	"regexp"
	"testing"
	"time"

	smtpmock "github.com/mocktools/go-smtp-mock/v2"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/notifyhub"
	"github.com/kopia/kopia/internal/testlogging"
)

// TestEmailSubjectStaysConstantAcrossDifferentEvents confirms that every email notification -- whatever
// happened -- shares one Subject line. Mail.app groups a conversation primarily by matching Subject text, so
// an event-specific subject ("Backup problem" vs "Backup summary") split what should be one ongoing thread
// into one thread per event type, even though References/In-Reply-To already agreed. The event itself must
// still be visible, as the first line of the body.
func TestEmailSubjectStaysConstantAcrossDifferentEvents(t *testing.T) {
	ctx := testlogging.Context(t)

	srv := smtpmock.New(smtpmock.ConfigurationAttr{LogServerActivity: true, LogToStdout: true})
	require.NoError(t, srv.Start())
	defer srv.Stop()

	path := settingsPath(t)
	require.NoError(t, notifyhub.SaveSettings(path, notifyhub.Settings{
		RepeatSeconds: notifyhub.DefaultRepeatSeconds,
		SMTP: notifyhub.SMTPSettings{
			Server: "localhost",
			Port:   srv.PortNumber(),
			From:   "kopia@example.com",
		},
	}))

	p := notifyhub.BuiltinProviders(path)[notifyhub.TypeEmail]
	d := notifyhub.NewDestination("d1", notifyhub.TypeEmail, "Email", "me@example.com")

	require.NoError(t, p.Send(ctx, d, "Backup problem", "Problem: snapshots cannot be read."))
	require.NoError(t, p.Send(ctx, d, "Backup summary, last 7 days", "7 sources, no issues."))

	require.Eventually(t, func() bool { return len(srv.Messages()) == 2 }, 10*time.Second, time.Second)

	subjectPattern := regexp.MustCompile(`(?m)^Subject: (.*)\r\n`)

	for i, want := range []string{"Backup problem", "Backup summary, last 7 days"} {
		raw := srv.Messages()[i].MsgRequest()

		m := subjectPattern.FindStringSubmatch(raw)
		require.Len(t, m, 2, "missing Subject header in:\n%v", raw)
		require.Equal(t, "Kopia notifications", m[1], "every email must share one subject so Mail.app threads them together")
		require.Contains(t, raw, want, "the event itself must still show, in the body")
	}
}

func settingsPath(t *testing.T) string {
	t.Helper()
	return t.TempDir() + "/notification-destinations.json"
}
