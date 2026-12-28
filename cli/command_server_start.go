package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	stderrors "errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/pkg/errors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	htpasswd "github.com/tg123/go-htpasswd"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/insecureserverbind"
	"github.com/kopia/kopia/internal/ospath"
	"github.com/kopia/kopia/internal/server"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/notification"
	"github.com/kopia/kopia/notification/sender/jsonsender"
	"github.com/kopia/kopia/repo"
)

const (
	defaultServerControlUsername = "server-control"
	serverRandomPasswordLength   = 32
)

type commandServerStart struct {
	co connectOptions

	serverStartHTMLPath string

	serverStartUI         bool
	serverStartGRPC       bool
	serverStartControlAPI bool

	serverStartRefreshInterval time.Duration
	serverStartInsecure        bool
	serveRepositoryClients     bool
	serverStartMaxConcurrency  int

	serverStartWithoutPassword bool
	serverStartRandomPassword  bool
	serverStartHtpasswdFile    string

	randomServerControlPassword bool
	serverControlUsername       string
	serverControlPassword       string

	serverAuthCookieSingingKey string

	serverStartShutdownWhenStdinClosed bool

	serverStartTLSGenerateCert          bool
	serverStartTLSCertFile              string
	serverStartTLSKeyFile               string
	serverStartTLSGenerateRSAKeySize    int
	serverStartTLSGenerateCertValidDays int
	serverStartTLSGenerateCertNames     []string
	serverStartTLSPrintFullServerCert   bool
	uiTitlePrefix                       string
	taskHistory                         bool
	verifier                            bool
	taskHistoryFile                     string
	taskHistoryDays                     int
	asyncRepoConnect                    bool
	persistentLogs                      bool
	debugScheduler                      bool
	minMaintenanceInterval              time.Duration

	shutdownGracePeriod  time.Duration
	kopiauiNotifications bool

	logServerRequests bool

	serverStartAllowDangerousUnauthenticatedNetwork bool

	disableCSRFTokenChecks bool // disable CSRF token checks - used for development/debugging only

	sf  serverFlags
	svc advancedAppServices
	out textOutput
}

func (c *commandServerStart) setup(svc advancedAppServices, parent commandParent) {
	cmd := parent.Command("start", "Start Kopia server")
	cmd.Flag("html", "Server the provided HTML at the root URL").ExistingDirVar(&c.serverStartHTMLPath)
	cmd.Flag("ui", "Start the server with HTML UI").Default("true").BoolVar(&c.serverStartUI)

	cmd.Flag("grpc", "Start the GRPC server").Default("true").BoolVar(&c.serverStartGRPC)
	cmd.Flag("control-api", "Start the control API").Default("true").BoolVar(&c.serverStartControlAPI)

	cmd.Flag("refresh-interval", "Frequency for refreshing repository status").Default("4h").DurationVar(&c.serverStartRefreshInterval)
	cmd.Flag("serve-repository-clients", "Serve the repository this server was started with (--config-file) to repository clients (kopia repo connect server); without it none are accepted").BoolVar(&c.serveRepositoryClients)
	cmd.Flag("insecure", "Allow insecure configurations (do not use in production)").Hidden().BoolVar(&c.serverStartInsecure)
	cmd.Flag("max-concurrency", "Maximum number of server goroutines").Default("0").IntVar(&c.serverStartMaxConcurrency)

	cmd.Flag(insecureserverbind.AllowDangerousUnauthenticatedNetworkFlag, insecureserverbind.AllowDangerousUnauthenticatedNetworkFlagHelp).
		Hidden().
		BoolVar(&c.serverStartAllowDangerousUnauthenticatedNetwork)

	cmd.Flag("without-password", "Start the server without a password").Hidden().BoolVar(&c.serverStartWithoutPassword)
	cmd.Flag("random-password", "Generate random password and print to stderr").Hidden().BoolVar(&c.serverStartRandomPassword)
	cmd.Flag("htpasswd-file", "Path to htpasswd file that contains allowed user@hostname entries").Hidden().ExistingFileVar(&c.serverStartHtpasswdFile)

	cmd.Flag("random-server-control-password", "Generate random server control password and print to stderr").Hidden().BoolVar(&c.randomServerControlPassword)
	cmd.Flag("server-control-username", "Server control username").Default(defaultServerControlUsername).Envar(svc.EnvName("KOPIA_SERVER_CONTROL_USER")).StringVar(&c.serverControlUsername)
	cmd.Flag("server-control-password", "Server control password").PlaceHolder("PASSWORD").Envar(svc.EnvName("KOPIA_SERVER_CONTROL_PASSWORD")).StringVar(&c.serverControlPassword)

	cmd.Flag("auth-cookie-signing-key", "Force particular auth cookie signing key").Envar(svc.EnvName("KOPIA_AUTH_COOKIE_SIGNING_KEY")).Hidden().StringVar(&c.serverAuthCookieSingingKey)
	cmd.Flag("log-scheduler", "Enable logging of scheduler actions").Hidden().Default("true").BoolVar(&c.debugScheduler)
	cmd.Flag("min-maintenance-interval", "Minimum maintenance interval").Hidden().Default("60s").DurationVar(&c.minMaintenanceInterval)

	cmd.Flag("shutdown-on-stdin", "Shut down the server when stdin handle has closed.").Hidden().BoolVar(&c.serverStartShutdownWhenStdinClosed)

	cmd.Flag("tls-generate-cert", "Generate TLS certificate").Hidden().BoolVar(&c.serverStartTLSGenerateCert)
	cmd.Flag("tls-cert-file", "TLS certificate PEM").StringVar(&c.serverStartTLSCertFile)
	cmd.Flag("tls-key-file", "TLS key PEM file").StringVar(&c.serverStartTLSKeyFile)
	cmd.Flag("tls-generate-rsa-key-size", "TLS RSA Key size (bits)").Hidden().Default("4096").IntVar(&c.serverStartTLSGenerateRSAKeySize)
	cmd.Flag("tls-generate-cert-valid-days", "How long should the TLS certificate be valid").Default("3650").Hidden().IntVar(&c.serverStartTLSGenerateCertValidDays)
	cmd.Flag("tls-generate-cert-name", "Host names/IP addresses to generate TLS certificate for").Default("127.0.0.1").Hidden().StringsVar(&c.serverStartTLSGenerateCertNames)
	cmd.Flag("tls-print-server-cert", "Print server certificate").Hidden().BoolVar(&c.serverStartTLSPrintFullServerCert)

	cmd.Flag("async-repo-connect", "Connect to repository asynchronously").Hidden().BoolVar(&c.asyncRepoConnect)
	cmd.Flag("persistent-logs", "Persist logs in a file").Default("true").BoolVar(&c.persistentLogs)
	cmd.Flag("ui-title-prefix", "UI title prefix").Hidden().Envar(svc.EnvName("KOPIA_UI_TITLE_PREFIX")).StringVar(&c.uiTitlePrefix)
	cmd.Flag("verifier", "Run backup health checks (recent snapshots, failed files, sample verification, restore of a random file) and notify about failures").Default("true").BoolVar(&c.verifier)
	cmd.Flag("task-history", "Keep a permanent history of tasks, their logs and snapshot errors in a SQLite database").Default("true").BoolVar(&c.taskHistory)
	cmd.Flag("task-history-file", "Path to the server's local database directory, via a legacy single-file name used only to find it (default: kopia-server.db in the Kopia config directory) -- the server itself now keeps kopia-config.db and kopia-ops.db alongside it").StringVar(&c.taskHistoryFile)
	cmd.Flag("task-history-days", "Keep finished tasks this many days (0 keeps them forever)").Default("730").IntVar(&c.taskHistoryDays)

	cmd.Flag("log-server-requests", "Log server requests").Hidden().BoolVar(&c.logServerRequests)
	cmd.Flag("disable-csrf-token-checks", "Disable CSRF token").Hidden().BoolVar(&c.disableCSRFTokenChecks)

	cmd.Flag("shutdown-grace-period", "Grace period for shutting down the server").Default("5s").DurationVar(&c.shutdownGracePeriod)

	cmd.Flag("kopiaui-notifications", "Enable notifications to be printed to stdout for KopiaUI").BoolVar(&c.kopiauiNotifications)

	c.sf.setup(svc, cmd)
	c.co.setup(svc, cmd)
	c.svc = svc
	c.out.setup(svc)

	cmd.Action(svc.baseActionWithContext(c.run))
}

// openLocalServerDB opens (creating if needed) the server's two local SQLite databases: kopia-config.db
// for the repo registry, source assignments, and (local_state table) UI preferences and verifier state --
// rarely-changing, user-authored state the server itself never writes to outside an explicit API call --
// and kopia-ops.db for task history, notification log, and storage-usage history, which the server writes
// continuously while running. Before this split both lived in one kopia-server.db file; if that file is
// still there and neither new file exists yet, taskstore.Open splits it once (see its own doc comment).
// Both are opened unconditionally, regardless of --task-history: the registry and local_state are
// load-bearing (the startup loop below needs the registry to know which repos to connect, and the UI needs
// its preferences), not optional features the way task history recording itself still is. --task-history=false
// means "don't wire this into the task manager for recording" (see serverStartOptions), not "don't create
// these files at all". Returns the config database's path alongside the store so callers that need the
// directory (LocalStateDir, for the few remaining files owned by other packages) don't have to re-derive
// the default themselves.
func (c *commandServerStart) openLocalServerDB() (*taskstore.Store, string, error) {
	legacyPath := c.taskHistoryFile
	if legacyPath == "" {
		legacyPath = filepath.Join(ospath.ConfigDir(), "kopia-server.db")
	}

	dir := filepath.Dir(legacyPath)
	configPath := filepath.Join(dir, "kopia-config.db")
	opsPath := filepath.Join(dir, "kopia-ops.db")

	db, err := taskstore.Open(configPath, opsPath, legacyPath)

	return db, configPath, errors.Wrap(err, "unable to open local server database")
}

// seedRepoRegistry returns every registered repo, seeding the registry with one entry for today's
// single-repo setup if it's empty (first start after upgrading to a registry-aware build, or a fresh
// install) -- nothing moves, no repository I/O, so this is trivially correct even before any repo has
// ever been connected. Deliberately doesn't read the repo's own description for a nicer display name:
// that needs the repo already open, which this runs before; renaming is a cheap follow-up later.
func (c *commandServerStart) seedRepoRegistry(db *taskstore.Store) ([]taskstore.RegisteredRepo, error) {
	repos, err := db.Repos()
	if err != nil {
		return nil, errors.Wrap(err, "unable to read repo registry")
	}

	if len(repos) > 0 {
		return repos, nil
	}

	seed := taskstore.RegisteredRepo{
		ID:          uuid.NewString(),
		DisplayName: placeholderDisplayName(c.svc.repositoryConfigFileName()),
		ConfigFile:  c.svc.repositoryConfigFileName(),
	}

	// Back up the config file now if it already exists (the common upgrade case: a pre-registry install
	// with an existing repository.config) -- not required=false's "no repo yet" case on a brand first
	// run, where there's nothing to back up yet and the first successful connect will populate it.
	if data, err := os.ReadFile(seed.ConfigFile); err == nil {
		seed.ConfigData = data
	}

	if err := db.AddRepo(seed); err != nil {
		return nil, errors.Wrap(err, "unable to seed repo registry")
	}

	return []taskstore.RegisteredRepo{seed}, nil
}

// placeholderDisplayName derives a seed name from configFile's directory, since no real name is
// knowable yet (the repo isn't open at seed time). Deliberately not the word "Default" -- that reads
// as a real, user-chosen name when it isn't one. This is nudging the user toward the Targets page's
// rename control, not a final name.
func placeholderDisplayName(configFile string) string {
	name := filepath.Base(filepath.Dir(configFile))
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "Unnamed Target"
	}

	return name
}

func (c *commandServerStart) serverStartOptions(ctx context.Context, db *taskstore.Store, dbFile string, repos []taskstore.RegisteredRepo) (*server.Options, error) {
	authn, err := c.getAuthenticator(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "unable to initialize authentication")
	}

	// --task-history still controls whether task/notification/verification recording is wired in, even
	// though the underlying database (and the registry inside it) is now always open -- see
	// openLocalServerDB's own doc comment.
	var (
		history       *taskstore.Store
		historyBackup string
		configBackup  string
	)

	if c.taskHistory {
		history = db
		historyBackup = filepath.Join(ospath.ConfigDir(), "task-history.backup.sqlite")
		configBackup = filepath.Join(ospath.ConfigDir(), "config.backup.sqlite")
	}

	return &server.Options{
		RepositoryServerRepoID: c.repositoryClientsRepoID(repos),
		EnableVerifier:         c.verifier,
		TaskHistory:            history,
		TaskHistoryRetention:   time.Duration(c.taskHistoryDays) * 24 * time.Hour, //nolint:mnd
		TaskHistoryBackupFile:  historyBackup,
		ConfigBackupFile:       configBackup,
		LocalDB:                db,                   // always set, independent of --task-history -- see openLocalServerDB
		LocalStateDir:          filepath.Dir(dbFile), // notification-destinations.json, exclusion-rules.json, ignored-errors.json

		ConfigFile:           c.svc.repositoryConfigFileName(),
		ConnectOptions:       c.co.toRepoConnectOptions(),
		RefreshInterval:      c.serverStartRefreshInterval,
		MaxConcurrency:       c.serverStartMaxConcurrency,
		Authenticator:        authn,
		Authorizer:           auth.DefaultAuthorizer(),
		AuthCookieSigningKey: c.serverAuthCookieSingingKey,
		UIUser:               c.sf.serverUsername,
		ServerControlUser:    c.serverControlUsername,
		LogRequests:          c.logServerRequests,
		PasswordPersist:      c.svc.passwordPersistenceStrategy(),
		UITitlePrefix:        c.uiTitlePrefix,
		PersistentLogs:       c.persistentLogs,

		DebugScheduler:         c.debugScheduler,
		MinMaintenanceInterval: c.minMaintenanceInterval,
		DisableCSRFTokenChecks: c.disableCSRFTokenChecks,

		EnableErrorNotifications: c.svc.enableErrorNotifications(),
		NotifyTemplateOptions:    c.svc.notificationTemplateOptions(),
	}, nil
}

// restoreConfigFileIfMissing writes entry's backed-up config bytes to disk if the file itself is
// missing but a backup exists. The registry keeps that backup specifically so a config file lost
// outside our own control (a stray disconnect/remove call, accidental deletion, disk corruption) is
// self-healing instead of requiring the original connect parameters to be reconstructed by hand -- see
// the incident this was built for in multi-repo/incident-default-repo-config-loss.md. A no-op when the
// file is already there, or when there's no backup yet (never connected successfully, or pre-dates this
// schema version).
func restoreConfigFileIfMissing(ctx context.Context, entry taskstore.RegisteredRepo) {
	if len(entry.ConfigData) == 0 {
		return
	}

	if _, err := os.Stat(entry.ConfigFile); err == nil || !os.IsNotExist(err) {
		return // already there, or some other stat error -- let the normal open path surface that
	}

	if err := os.MkdirAll(filepath.Dir(entry.ConfigFile), 0o700); err != nil { //nolint:mnd
		log(ctx).Errorf("unable to restore repository config for %q: %v", entry.ID, err)
		return
	}

	if err := os.WriteFile(entry.ConfigFile, entry.ConfigData, 0o600); err != nil { //nolint:mnd
		log(ctx).Errorf("unable to restore repository config for %q: %v", entry.ID, err)
		return
	}

	log(ctx).Infof("restored repository config for %q from the registry backup", entry.ID)
}

// refreshRepoConfigBackup re-reads entry's config file after a successful connect and updates the
// registry's backup copy -- keeps the backup from going stale, since kopia's own code periodically
// rewrites the file in place (format-blob cache refresh). Logged, not fatal, on failure: the repo is
// already connected either way.
func refreshRepoConfigBackup(ctx context.Context, db *taskstore.Store, entry taskstore.RegisteredRepo) {
	data, err := os.ReadFile(entry.ConfigFile)
	if err != nil {
		log(ctx).Errorf("unable to back up repository config for %q: %v", entry.ID, err)
		return
	}

	if err := db.SetRepoConfigData(entry.ID, data); err != nil {
		log(ctx).Errorf("unable to back up repository config for %q: %v", entry.ID, err)
	}
}

// isStartupRepo says whether entry is the repository the server was started with (--config-file): the one the
// registry was seeded from. Nothing else about it is special.
func (c *commandServerStart) isStartupRepo(entry taskstore.RegisteredRepo) bool {
	return entry.ConfigFile == c.svc.repositoryConfigFileName()
}

// repositoryClientsRepoID is the target repository clients are served from: the startup repository when
// --serve-repository-clients is given, otherwise none.
func (c *commandServerStart) repositoryClientsRepoID(repos []taskstore.RegisteredRepo) string {
	if !c.serveRepositoryClients {
		return ""
	}

	for _, entry := range repos {
		if c.isStartupRepo(entry) {
			return entry.ID
		}
	}

	return ""
}

// repoInitializer returns entry's InitRepositoryFunc. The repository the server was started with keeps using
// c.svc.openRepository's exact existing semantics (in particular, required=false's tolerance of "no
// repository.config yet" on a brand first run -- the registry seeds an entry pointing at that path before
// it necessarily exists). Every other registered repo was only ever added after its config file was
// already validated once (see the new "repo add" API/CLI), so openRepositoryAt's plain "open or error" is
// the right behavior for those. Either way, a missing-but-backed-up config file is restored first, and a
// successful open refreshes that backup in turn.
func (c *commandServerStart) repoInitializer(db *taskstore.Store, entry taskstore.RegisteredRepo) server.InitRepositoryFunc {
	open := func(ctx context.Context) (repo.Repository, error) {
		if c.isStartupRepo(entry) {
			return c.svc.openRepository(ctx, false)
		}

		return c.svc.openRepositoryAt(ctx, entry.ConfigFile)
	}

	return func(ctx context.Context) (repo.Repository, error) {
		restoreConfigFileIfMissing(ctx, entry)

		rep, err := open(ctx)
		if err == nil {
			refreshRepoConfigBackup(ctx, db, entry)
		}

		return rep, err
	}
}

// initRepositoriesPossiblyAsync connects every registered repo concurrently -- one goroutine each, so a
// slow or unreachable repo never delays another's connection -- and, in the default synchronous mode
// (!c.asyncRepoConnect), waits for all of them before returning. Only the startup repository's own failure
// aborts server startup, preserving today's exact single-repo behavior; any other repo's failure is
// logged and leaves it simply not connected (visible as such via GET /api/v1/repos), the same way a
// repo-add gone wrong would show up later.
func (c *commandServerStart) initRepositoriesPossiblyAsync(ctx context.Context, srv *server.Server, db *taskstore.Store, repos []taskstore.RegisteredRepo) error {
	var (
		wg         sync.WaitGroup
		startupErr error
	)

	for _, entry := range repos {
		initialize := c.repoInitializer(db, entry)
		if c.asyncRepoConnect {
			// retry initialization indefinitely
			initialize = server.RetryInitRepository(initialize)
		}

		wg.Add(1)

		go func(entry taskstore.RegisteredRepo) {
			defer wg.Done()

			_, err := srv.InitRepositoryAsync(ctx, entry.ID, "Open", initialize, !c.asyncRepoConnect, c.asyncRepoConnect)
			if err == nil {
				return
			}

			if c.isStartupRepo(entry) {
				startupErr = err
				return
			}

			log(ctx).Errorf("unable to initialize repository %q: %v", entry.ID, err)
		}(entry)
	}

	wg.Wait()

	return errors.Wrap(startupErr, "unable to initialize repository")
}

// currentRepos re-reads the registry for shutdown's disconnect loop -- a read error here must not stop
// the server from shutting down, so it's logged and treated as "nothing to disconnect" rather than
// propagated.
func (c *commandServerStart) currentRepos(ctx context.Context, db *taskstore.Store) []taskstore.RegisteredRepo {
	repos, err := db.Repos()
	if err != nil {
		log(ctx).Errorf("unable to read repo registry for shutdown: %v", err)
		return nil
	}

	return repos
}

func (c *commandServerStart) run(ctx context.Context) (reterr error) {
	if err := insecureserverbind.ValidateListenAddressIfRestricted(
		c.serverStartInsecure,
		c.serverStartWithoutPassword,
		c.serverStartAllowDangerousUnauthenticatedNetwork,
		c.sf.serverAddress,
	); err != nil {
		return errors.Wrap(err, "listen address not allowed for insecure server without password")
	}

	db, dbFile, err := c.openLocalServerDB()
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck

	repos, err := c.seedRepoRegistry(db)
	if err != nil {
		return err
	}

	opts, err := c.serverStartOptions(ctx, db, dbFile, repos)
	if err != nil {
		return err
	}

	srv, err := server.New(ctx, opts)
	if err != nil {
		return errors.Wrap(err, "unable to initialize server")
	}

	if err = c.initRepositoriesPossiblyAsync(ctx, srv, db, repos); err != nil {
		return errors.Wrap(err, "unable to initialize repository")
	}

	defer func() {
		// cleanup: disconnect every registered repo, then stop the scheduler and release process-lifetime
		// resources. Re-reads the registry rather than reusing the startup-time `repos` slice, in case
		// "repo add"/"repo remove" changed it while the server was running.
		for _, entry := range c.currentRepos(ctx, db) {
			if err := srv.DisconnectRepo(ctx, entry.ID); err != nil {
				reterr = stderrors.Join(reterr, errors.Wrapf(err, "error disconnecting repository %q", entry.ID))
			}
		}

		if err := srv.Close(ctx); err != nil {
			reterr = stderrors.Join(reterr, errors.Wrap(err, "error closing server"))
		}
	}()

	httpServer := &http.Server{
		ReadHeaderTimeout: 15 * time.Second, //nolint:mnd
		Addr:              stripProtocol(c.sf.serverAddress),
		BaseContext: func(_ net.Listener) context.Context {
			return ctx
		},
	}

	srv.OnShutdown = func(ctx context.Context) error {
		ctx2, cancel := context.WithTimeout(ctx, c.shutdownGracePeriod)
		defer cancel()

		// wait for all connections to finish within a shutdown grace period
		log(ctx2).Debugf("attempting graceful shutdown for %v", c.shutdownGracePeriod)

		// Gracefully shutdown GRPC server first to close GRPC connections
		log(ctx2).Debug("shutting down GRPC server")
		srv.ShutdownGRPCServer()
		log(ctx2).Debug("GRPC server shutdown completed")

		if serr := httpServer.Shutdown(ctx2); serr != nil {
			// graceful shutdown unsuccessful, force close
			log(ctx2).Debugf("unable to shut down gracefully - closing: %v", serr)
			return errors.Wrap(httpServer.Close(), "close")
		}

		log(ctx2).Debug("graceful shutdown succeeded")

		return nil
	}

	c.svc.onTerminate(func() {
		shutdownHTTPServer(ctx, httpServer)
	})

	c.svc.onRepositoryFatalError(func(_ error) {
		if serr := httpServer.Shutdown(ctx); serr != nil {
			log(ctx).Debugf("unable to shut down: %v", serr)
		}
	})

	m := mux.NewRouter()

	c.setupHandlers(srv, m)

	// init prometheus after adding interceptors that require credentials, so that this
	// handler can be called without auth
	initPrometheus(m)

	var handler http.Handler = m

	if c.serverStartGRPC {
		handler = srv.GRPCRouterHandler(handler)
	}

	httpServer.Handler = handler

	if c.serverStartShutdownWhenStdinClosed {
		log(ctx).Info("Server will close when stdin is closed...")

		go func() {
			ctx := context.WithoutCancel(ctx)
			// consume all stdin and close the server when it closes
			io.Copy(io.Discard, os.Stdin) //nolint:errcheck
			shutdownHTTPServer(ctx, httpServer)
		}()
	}

	onExternalConfigReloadRequest(srv.Refresh)

	// enable notification to be printed to stderr where KopiaUI will pick it up
	if c.kopiauiNotifications {
		notification.AdditionalSenders = append(notification.AdditionalSenders,
			jsonsender.NewJSONSender(
				"NOTIFICATION: ",
				c.out.stderr(),
				notification.SeverityVerbose))
	}

	return c.startServerWithOptionalTLS(ctx, httpServer)
}

func shutdownHTTPServer(ctx context.Context, httpServer *http.Server) {
	log(ctx).Info("Shutting down HTTP server ...")

	if err := httpServer.Shutdown(ctx); err != nil {
		log(ctx).Errorln("unable to shut down HTTP server:", err)
	}
}

func (c *commandServerStart) setupHandlers(srv *server.Server, m *mux.Router) {
	if c.serverStartControlAPI {
		srv.SetupControlAPIHandlers(m)
	}

	if c.serverStartUI {
		srv.SetupHTMLUIAPIHandlers(m)

		if c.serverStartHTMLPath != "" {
			srv.ServeStaticFiles(m, http.Dir(c.serverStartHTMLPath))
		} else {
			srv.ServeStaticFiles(m, server.AssetFile())
		}
	}
}

func initPrometheus(m *mux.Router) {
	m.Handle("/metrics", promhttp.Handler())
}

func stripProtocol(addr string) string {
	return strings.TrimPrefix(strings.TrimPrefix(addr, "https://"), "http://")
}

func (c *commandServerStart) getAuthenticator(ctx context.Context) (auth.Authenticator, error) {
	var authenticators []auth.Authenticator

	// handle passwords (UI and remote) from htpasswd file.
	if c.serverStartHtpasswdFile != "" {
		f, err := htpasswd.New(c.serverStartHtpasswdFile, htpasswd.DefaultSystems, nil)
		if err != nil {
			return nil, errors.Wrap(err, "error initializing htpasswd")
		}

		authenticators = append(authenticators, auth.AuthenticateHtpasswdFile(f))
	}

	// handle UI password (--without-password, --password or --random-password)
	switch {
	case c.serverStartWithoutPassword:
		if !c.serverStartInsecure {
			return nil, errors.New("--without-password specified without --insecure, refusing to start server")
		}

		return nil, nil

	case c.sf.serverPassword != "":
		authenticators = append(authenticators, auth.AuthenticateSingleUser(c.sf.serverUsername, c.sf.serverPassword))

	case c.serverStartRandomPassword:
		// generate very long random one-time password
		b := make([]byte, serverRandomPasswordLength)
		io.ReadFull(rand.Reader, b) //nolint:errcheck

		randomPassword := hex.EncodeToString(b)

		// print it to the stderr bypassing any log file so that the user or calling process can connect
		fmt.Fprintln(c.out.stderr(), "SERVER PASSWORD:", randomPassword) //nolint:errcheck

		authenticators = append(authenticators, auth.AuthenticateSingleUser(c.sf.serverUsername, randomPassword))
	}

	// handle server control password
	switch {
	case c.serverControlPassword != "":
		authenticators = append(authenticators, auth.AuthenticateSingleUser(c.serverControlUsername, c.serverControlPassword))

	case c.randomServerControlPassword:
		// generate very long random one-time password
		b := make([]byte, serverRandomPasswordLength)
		io.ReadFull(rand.Reader, b) //nolint:errcheck

		randomPassword := hex.EncodeToString(b)

		// print it to the stderr bypassing any log file so that the user or calling process can connect
		fmt.Fprintln(c.out.stderr(), "SERVER CONTROL PASSWORD:", randomPassword) //nolint:errcheck

		authenticators = append(authenticators, auth.AuthenticateSingleUser(c.serverControlUsername, randomPassword))
	}

	log(ctx).Infof(`
Server will allow connections from users whose accounts are stored in the repository.
User accounts can be added using 'kopia server user add'.
`)

	// handle user accounts stored in the repository
	authenticators = append(authenticators, auth.AuthenticateRepositoryUsers())

	return auth.CombineAuthenticators(authenticators...), nil
}
