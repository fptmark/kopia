package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/natefinch/atomic"
	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/gather"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/blob/s3"
	"github.com/kopia/kopia/repo/blob/throttling"
	"github.com/kopia/kopia/repo/compression"
	"github.com/kopia/kopia/repo/content"
	"github.com/kopia/kopia/repo/ecc"
	"github.com/kopia/kopia/repo/encryption"
	"github.com/kopia/kopia/repo/format"
	"github.com/kopia/kopia/repo/hashing"
	"github.com/kopia/kopia/repo/maintenance"
	"github.com/kopia/kopia/repo/splitter"
	"github.com/kopia/kopia/snapshot/policy"
)

const syncConnectWaitTime = 5 * time.Second

func handleRepoStatus(_ context.Context, rc requestContext) (any, *apiError) {
	if rc.rep == nil {
		return &serverapi.StatusResponse{
			Connected:      false,
			InitRepoTaskID: rc.srv.getInitRepositoryTaskID(rc.repoID),
		}, nil
	}

	dr, ok := rc.rep.(repo.DirectRepository)
	if ok {
		contentFormat := dr.ContentReader().ContentFormat()

		// this gets potentially stale parameters
		mp := contentFormat.GetCachedMutableParameters()

		return &serverapi.StatusResponse{
			Connected:                  true,
			ConfigFile:                 dr.ConfigFilename(),
			FormatVersion:              mp.Version,
			Hash:                       contentFormat.GetHashFunction(),
			Encryption:                 contentFormat.GetEncryptionAlgorithm(),
			ECC:                        contentFormat.GetECCAlgorithm(),
			ECCOverheadPercent:         contentFormat.GetECCOverheadPercent(),
			MaxPackSize:                mp.MaxPackSize,
			Splitter:                   dr.ObjectFormat().Splitter,
			Storage:                    dr.BlobReader().ConnectionInfo().Type,
			StorageLocation:            blobConnectionLocation(dr.BlobReader().ConnectionInfo()),
			ClientOptions:              dr.ClientOptions(),
			SupportsContentCompression: dr.ContentReader().SupportsContentCompression(),
		}, nil
	}

	type remoteRepository interface {
		APIServerURL() string
		SupportsContentCompression() bool
	}

	result := &serverapi.StatusResponse{
		Connected:     true,
		ClientOptions: rc.rep.ClientOptions(),
	}

	if rr, ok := rc.rep.(remoteRepository); ok {
		result.APIServerURL = rr.APIServerURL()
		result.SupportsContentCompression = rr.SupportsContentCompression()
	}

	return result, nil
}

func maybeDecodeToken(req *serverapi.ConnectRepositoryRequest) *apiError {
	if req.Token != "" {
		ci, password, err := repo.DecodeToken(req.Token)
		if err != nil {
			return requestError(serverapi.ErrorInvalidToken, "invalid token: "+err.Error())
		}

		req.Storage = ci
		if password != "" {
			req.Password = password
		}
	}

	return nil
}

func handleRepoCreate(ctx context.Context, rc requestContext) (any, *apiError) {
	if rc.rep != nil {
		return nil, requestError(serverapi.ErrorAlreadyConnected, "already connected")
	}

	var req serverapi.CreateRepositoryRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, unableToDecodeRequest(err)
	}

	if err := maybeDecodeToken(&req.ConnectRepositoryRequest); err != nil {
		return nil, err
	}

	st, err := blob.NewStorage(ctx, req.Storage, true)
	if err != nil {
		return nil, requestError(serverapi.ErrorStorageConnection, "unable to connect to storage: "+err.Error())
	}
	defer st.Close(ctx) //nolint:errcheck

	if err = repo.Initialize(ctx, st, &req.NewRepositoryOptions, req.Password); err != nil {
		return nil, repoErrorToAPIError(err)
	}

	opts := rc.srv.getOptions()

	newRepo, err := connectAndOpen(ctx, req.Storage, req.Password, rc.srv.getConnectOptions(req.ClientOptions), opts.ConfigFile, opts)
	if err != nil {
		return nil, repoErrorToAPIError(err)
	}

	err = rc.srv.ConnectRepo(ctx, rc.repoID, newRepo)
	if err != nil {
		return nil, repoErrorToAPIError(err)
	}

	if err := seedNewRepoDefaults(ctx, newRepo, policy.DefaultPolicy); err != nil {
		return nil, internalServerError(err)
	}

	return handleRepoStatus(ctx, rc)
}

// seedNewRepo makes a freshly initialized target ready. Its global policy is the app's Global template -- not
// Kopia's built-in defaults, which are what the Global template exists to replace -- plus the global rules, so it
// says what they say from the start instead of showing up as drift in the health check.
func (s *Server) seedNewRepo(ctx context.Context, rep repo.Repository, id string) error {
	global := &policy.Policy{}

	if db := s.options.LocalDB; db != nil {
		tpl, err := loadPolicyTemplate(db, taskstore.PolicyTemplateGlobal, "")
		if err != nil {
			return err
		}

		global = tpl
	}

	global.Labels = nil
	global.FilesPolicy.IgnoreRules = nil // those are the rules, applied below

	if err := seedNewRepoDefaults(ctx, rep, global); err != nil {
		return err
	}

	if s.rules == nil {
		return nil
	}

	if _, err := s.applyExclusions(ctx, rep, id, nil, true); err != nil {
		return errors.Wrap(err, "unable to apply the global rules")
	}

	return nil
}

// seedNewRepoDefaults writes the given global policy and the default maintenance params into a freshly
// initialized repository -- shared by handleRepoCreate (the legacy single-repo path, which passes Kopia's own
// default policy) and seedNewRepo (a new target).
func seedNewRepoDefaults(ctx context.Context, rep repo.Repository, global *policy.Policy) error {
	return repo.WriteSession(ctx, rep, repo.WriteSessionOptions{
		Purpose: "seedNewRepoDefaults",
	}, func(ctx context.Context, w repo.RepositoryWriter) error {
		if err := policy.SetPolicy(ctx, w, policy.GlobalPolicySourceInfo, global); err != nil {
			return errors.Wrap(err, "set global policy")
		}

		p := maintenance.DefaultParams()
		p.Owner = w.ClientOptions().UsernameAtHost()

		if err := maintenance.SetParams(ctx, w, &p); err != nil {
			return errors.Wrap(err, "unable to set maintenance params")
		}

		return nil
	})
}

func handleRepoExists(ctx context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.CheckRepositoryExistsRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, unableToDecodeRequest(err)
	}

	st, err := blob.NewStorage(ctx, req.Storage, false)
	if err != nil {
		// filesystem storage (unlike S3/SFTP/etc.) stats its directory just to open it, so a brand-new
		// target whose directory doesn't exist yet fails right here instead of reaching the ErrBlobNotFound
		// check below -- the normal first-time-setup case, not a real error, so it gets the same
		// "not initialized, go ahead and create it" treatment as any other backend's missing-blob case.
		if errors.Is(err, os.ErrNotExist) {
			return nil, requestError(serverapi.ErrorNotInitialized, "repository not initialized")
		}

		return nil, internalServerError(err)
	}

	defer st.Close(ctx) //nolint:errcheck

	var tmp gather.WriteBuffer
	defer tmp.Close()

	if err := st.GetBlob(ctx, format.KopiaRepositoryBlobID, 0, -1, &tmp); err != nil {
		if errors.Is(err, blob.ErrBlobNotFound) {
			return nil, requestError(serverapi.ErrorNotInitialized, "repository not initialized")
		}

		return nil, internalServerError(err)
	}

	return serverapi.Empty{}, nil
}

func handleCreateS3Bucket(ctx context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.CreateS3BucketRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, unableToDecodeRequest(err)
	}

	if req.Storage.Type != "s3" {
		return nil, requestError(serverapi.ErrorMalformedRequest, "storage type must be s3")
	}

	opt, ok := req.Storage.Config.(*s3.Options)
	if !ok {
		return nil, requestError(serverapi.ErrorMalformedRequest, "invalid s3 storage config")
	}

	if err := s3.CreateBucket(ctx, opt); err != nil {
		return nil, repoErrorToAPIError(err)
	}

	return serverapi.Empty{}, nil
}

func handleRepoConnect(ctx context.Context, rc requestContext) (any, *apiError) {
	if rc.rep != nil {
		return nil, requestError(serverapi.ErrorAlreadyConnected, "already connected")
	}

	var req serverapi.ConnectRepositoryRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, unableToDecodeRequest(err)
	}

	if err := maybeDecodeToken(&req); err != nil {
		return nil, err
	}

	connOpts := rc.srv.getConnectOptions(req.ClientOptions)
	opts := rc.srv.getOptions()

	asyncTaskID, err := rc.srv.InitRepositoryAsync(ctx, rc.repoID, "Connect",
		func(ctx context.Context) (repo.Repository, error) {
			if req.APIServer != nil {
				return connectAPIServerAndOpen(ctx, req.APIServer, req.Password, connOpts, opts.ConfigFile, opts)
			}

			return connectAndOpen(ctx, req.Storage, req.Password, connOpts, opts.ConfigFile, opts)
		}, false, false)
	if err != nil {
		return nil, repoErrorToAPIError(err)
	}

	wt := syncConnectWaitTime
	if sec := req.SyncWaitTimeSeconds; sec != 0 {
		wt = time.Second * time.Duration(sec)
	}

	if ti, ok := rc.srv.taskManager().WaitForTask(ctx, asyncTaskID, wt); ok {
		if ti.Error != nil {
			// task has already finished synchronously and failed.
			return nil, repoErrorToAPIError(ti.Error)
		}
	}

	return handleRepoStatus(ctx, rc)
}

func handleRepoSetDescription(ctx context.Context, rc requestContext) (any, *apiError) {
	var req repo.ClientOptions

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, unableToDecodeRequest(err)
	}

	cliOpt := rc.rep.ClientOptions()
	cliOpt.Description = req.Description

	if err := repo.SetClientOptions(ctx, rc.srv.getOptions().ConfigFile, cliOpt); err != nil {
		return nil, internalServerError(err)
	}

	rc.rep.UpdateDescription(req.Description)

	return handleRepoStatus(ctx, rc)
}

func handleRepoSupportedAlgorithms(_ context.Context, _ requestContext) (any, *apiError) {
	res := &serverapi.SupportedAlgorithmsResponse{
		DefaultHashAlgorithm:    hashing.DefaultAlgorithm,
		SupportedHashAlgorithms: toAlgorithmInfo(hashing.SupportedAlgorithms(), neverDeprecated),

		DefaultEncryptionAlgorithm:    encryption.DefaultAlgorithm,
		SupportedEncryptionAlgorithms: toAlgorithmInfo(encryption.SupportedAlgorithms(false), neverDeprecated),

		DefaultECCAlgorithm:    ecc.DefaultAlgorithm,
		SupportedECCAlgorithms: toAlgorithmInfo(ecc.SupportedAlgorithms(), neverDeprecated),

		DefaultSplitterAlgorithm:    splitter.DefaultAlgorithm,
		SupportedSplitterAlgorithms: toAlgorithmInfo(splitter.SupportedAlgorithms(), neverDeprecated),
	}

	for k := range compression.ByName {
		res.SupportedCompressionAlgorithms = append(res.SupportedCompressionAlgorithms, serverapi.AlgorithmInfo{
			ID:         string(k),
			Deprecated: compression.IsDeprecated[k],
		})
	}

	sortAlgorithms(res.SupportedHashAlgorithms)
	sortAlgorithms(res.SupportedEncryptionAlgorithms)
	sortAlgorithms(res.SupportedECCAlgorithms)
	sortAlgorithms(res.SupportedCompressionAlgorithms)
	sortAlgorithms(res.SupportedSplitterAlgorithms)

	return res, nil
}

func neverDeprecated(string) bool {
	return false
}

func toAlgorithmInfo(names []string, isDeprecated func(id string) bool) []serverapi.AlgorithmInfo {
	var result []serverapi.AlgorithmInfo

	for _, n := range names {
		result = append(result, serverapi.AlgorithmInfo{
			ID:         n,
			Deprecated: isDeprecated(n),
		})
	}

	return result
}

func sortAlgorithms(a []serverapi.AlgorithmInfo) {
	sort.Slice(a, func(i, j int) bool {
		if l, r := a[i].Deprecated, a[j].Deprecated; l != r {
			// non-deprecated first
			return !l
		}

		return a[i].ID < a[j].ID
	})
}

func handleRepoGetThrottle(_ context.Context, rc requestContext) (any, *apiError) {
	dr, ok := rc.rep.(repo.DirectRepository)
	if !ok {
		return nil, requestError(serverapi.ErrorStorageConnection, "no direct storage connection")
	}

	return dr.Throttler().Limits(), nil
}

func handleRepoSetThrottle(_ context.Context, rc requestContext) (any, *apiError) {
	dr, ok := rc.rep.(repo.DirectRepository)
	if !ok {
		return nil, requestError(serverapi.ErrorStorageConnection, "no direct storage connection")
	}

	var req throttling.Limits
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, unableToDecodeRequest(err)
	}

	if err := dr.Throttler().SetLimits(req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "unable to set limits: "+err.Error())
	}

	return &serverapi.Empty{}, nil
}

// fileDataCacheBytes is how much file data a target's cache may hold. Nothing in the app asks for file data to be
// kept (verify, maintenance, restore and downloads skip the cache); only a mounted snapshot reads the same pieces
// repeatedly, and its copies are cleared when the last mount goes. The limit is just a bound on that.
const fileDataCacheBytes = 500 << 20

func (s *Server) getConnectOptions(cliOpts repo.ClientOptions) *repo.ConnectOptions {
	o := *s.options.ConnectOptions
	o.ClientOptions = o.Override(cliOpts)

	// an unset metadata size falls back to the file data size, so it is set first: the folder-listing cache keeps
	// the size it had
	if o.MetadataCacheSizeBytes == 0 {
		o.MetadataCacheSizeBytes = o.ContentCacheSizeBytes
	}

	if o.ContentCacheSizeBytes > fileDataCacheBytes {
		o.ContentCacheSizeBytes = fileDataCacheBytes
	}

	return &o
}

// connectAPIServerAndOpen connects to a repository server and opens it, writing configFile -- callers
// must pass the right repo id's own config path (see configFileFor): this used to always read
// opts.ConfigFile, which silently clobbered the legacy repo's config file the moment a second repo id
// was ever involved.
func connectAPIServerAndOpen(ctx context.Context, si *repo.APIServerInfo, password string, connectOpts *repo.ConnectOptions, configFile string, opts *Options) (repo.Repository, error) {
	if err := passwordpersist.OnSuccess(
		ctx, repo.ConnectAPIServer(ctx, configFile, si, password, connectOpts),
		opts.PasswordPersist, configFile, password); err != nil {
		return nil, errors.Wrap(err, "error connecting to API server")
	}

	//nolint:wrapcheck
	return repo.Open(ctx, configFile, password, nil)
}

// connectAndOpen connects to storage and opens it, writing configFile -- see connectAPIServerAndOpen's
// comment on why this must never fall back to opts.ConfigFile internally.
func connectAndOpen(ctx context.Context, conn blob.ConnectionInfo, password string, connectOpts *repo.ConnectOptions, configFile string, opts *Options) (repo.Repository, error) {
	st, err := blob.NewStorage(ctx, conn, false)
	if err != nil {
		return nil, errors.Wrap(err, "can't open storage")
	}
	defer st.Close(ctx) //nolint:errcheck

	if err = passwordpersist.OnSuccess(
		ctx, repo.Connect(ctx, configFile, st, password, connectOpts),
		opts.PasswordPersist, configFile, password); err != nil {
		return nil, errors.Wrap(err, "error connecting")
	}

	//nolint:wrapcheck
	return repo.Open(ctx, configFile, password, nil)
}

func handleRepoDisconnect(ctx context.Context, rc requestContext) (any, *apiError) {
	if err := rc.srv.disconnect(ctx, rc.repoID); err != nil {
		return nil, internalServerError(err)
	}

	return &serverapi.Empty{}, nil
}

// configFileFor resolves id's own repository.config path via the multi-repo registry, falling back to
// s.options.ConfigFile (the legacy, single-repo default) when the registry doesn't have it -- LocalDB
// is nil in some tests that never set up a local database, and a repo connected outside the registry
// (shouldn't happen via any real code path, but defensively) should still resolve to something sane for
// id == LegacyRepoID specifically.
func (s *Server) configFileFor(id string) string {
	if s.options.LocalDB != nil {
		if r, ok, err := s.options.LocalDB.GetRepo(id); err == nil && ok {
			return r.ConfigFile
		}
	}

	return s.options.ConfigFile
}

// disconnect tears down id's connection and its on-disk credentials/config -- never its repository data.
// Resolves id's own config file via the registry: before multi-repo Stage 4, this always used
// s.options.ConfigFile unconditionally, which was correct with exactly one repo ever connected but would
// have torn down the WRONG repo's config/password once a second one existed.
func (s *Server) disconnect(ctx context.Context, id string) error {
	configFile := s.configFileFor(id)

	if err := s.DisconnectRepo(ctx, id); err != nil {
		return err
	}

	if err := repo.Disconnect(ctx, configFile); err != nil {
		//nolint:wrapcheck
		return err
	}

	if err := s.options.PasswordPersist.DeletePassword(ctx, configFile); err != nil {
		//nolint:wrapcheck
		return err
	}

	return nil
}

// handleReposList lists every repo the server knows about (multi-repo Stage 4's registry), plus whether
// each one is currently connected. Repo-agnostic -- not wrapped with a {repoID} route, since it's not
// about any one repo.
func handleReposList(_ context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, internalServerError(errors.New("not a *Server"))
	}

	resp := &serverapi.ReposResponse{Repos: []serverapi.RegisteredRepoStatus{}}

	if srv.options.LocalDB == nil {
		return resp, nil
	}

	entries, err := srv.options.LocalDB.Repos()
	if err != nil {
		return nil, internalServerError(err)
	}

	srv.serverMutex.RLock()
	connected := make(map[string]bool, len(srv.repos))
	for id := range srv.repos {
		connected[id] = true
	}
	srv.serverMutex.RUnlock()

	for _, e := range entries {
		storageType := srv.repoStorageType(e.ID)

		resp.Repos = append(resp.Repos, serverapi.RegisteredRepoStatus{
			ID:                           e.ID,
			DisplayName:                  e.DisplayName,
			ConfigFile:                   e.ConfigFile,
			Connected:                    connected[e.ID],
			StorageType:                  storageType,
			StallTimeoutSeconds:          e.StallTimeoutSeconds,
			EffectiveStallTimeoutSeconds: int(srv.storageStallTimeout(e.ID).Seconds()),
		})
	}

	return resp, nil
}

// openRegisteredRepo opens an already-existing repository.config at configFile for registration (multi-repo
// Stage 4's "repo add"): resolves the password from the server's own keychain first, same as the legacy
// repo, falling back to explicitPassword if provided -- persisted on success so a future server restart
// resolves it from the keychain too, exactly like any other repo.
func openRegisteredRepo(ctx context.Context, configFile, explicitPassword string, opts *Options) (repo.Repository, error) {
	pass, err := opts.PasswordPersist.GetPassword(ctx, configFile)
	if err != nil {
		if explicitPassword == "" {
			return nil, errors.Wrap(err, "unable to resolve password; pass one explicitly to register this repo")
		}

		pass = explicitPassword
	}

	r, openErr := repo.Open(ctx, configFile, pass, nil)

	if explicitPassword != "" {
		if perr := passwordpersist.OnSuccess(ctx, openErr, opts.PasswordPersist, configFile, pass); perr != nil {
			userLog(ctx).Infof("unable to persist password for %v: %v", configFile, perr)
		}
	}

	//nolint:wrapcheck
	return r, openErr
}

// handleReposAdd registers an already-existing repository.config with the server and connects it
// (multi-repo Stage 4's "repo add"). The repo's own storage/credentials must already be set up --
// this does not create new storage, only opens and registers it, mirroring the CLI's own
// `kopia repository connect` + `kopia server repo add` two-step flow.
func handleReposAdd(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, internalServerError(errors.New("not a *Server"))
	}

	if srv.options.LocalDB == nil {
		return nil, internalServerError(errors.New("repo registry not available"))
	}

	var req serverapi.AddRepoRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, unableToDecodeRequest(err)
	}

	if req.DisplayName == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, taskstore.ErrInvalidDisplayName.Error())
	}

	rep, err := openRegisteredRepo(ctx, req.ConfigFile, req.Password, srv.getOptions())
	if err != nil {
		return nil, repoErrorToAPIError(err)
	}

	entry := taskstore.RegisteredRepo{ID: req.ID, DisplayName: req.DisplayName, ConfigFile: req.ConfigFile}

	// Back up the config file's bytes immediately -- it just opened successfully, so the file is known
	// good right now. A read failure here is logged, not fatal: the repo already connected fine, and the
	// next successful connect (e.g. after a server restart) will populate the backup anyway.
	if data, rerr := os.ReadFile(req.ConfigFile); rerr != nil {
		userLog(ctx).Errorf("unable to back up repository config for %q: %v", req.ID, rerr)
	} else {
		entry.ConfigData = data
	}

	if err := srv.options.LocalDB.AddRepo(entry); err != nil {
		rep.Close(ctx) //nolint:errcheck

		if errors.Is(err, taskstore.ErrInvalidRepoID) || errors.Is(err, taskstore.ErrRepoAlreadyRegistered) {
			return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
		}

		return nil, internalServerError(err)
	}

	if err := srv.ConnectRepo(ctx, req.ID, rep); err != nil {
		return nil, internalServerError(err)
	}

	return &serverapi.Empty{}, nil
}

// handleReposRemove unregisters rc.repoID and disconnects it (multi-repo Stage 4's "repo remove"). Never
// touches that repo's data -- same "disconnect never deletes" principle as the legacy repo's disconnect.
// handleReposRemove unregisters a repo (never touches its stored data), or, with ?deleteData=true,
// permanently deletes every blob in its storage first -- a distinct, destructive action: unassigning one
// source from a repo (handleSourcesUnassign) can already optionally delete that one source's data, but
// nothing previously deleted an entire repo's data in one step. deleteData requires the repo be currently
// connected (same requirement as any other write to it); a disconnected repo can still be unregistered,
// just not have its data deleted in the same request.
func handleReposRemove(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, internalServerError(errors.New("not a *Server"))
	}

	if rc.queryParam("deleteData") == "true" {
		dr, ok := rc.rep.(repo.DirectRepository)
		if !ok {
			return nil, requestError(serverapi.ErrorStorageConnection, "the target must be connected to delete its data")
		}

		deleted, failed, err := deleteAllRepoBlobs(ctx, dr)
		if err != nil {
			// the repo couldn't even be opened for writing (format blob gone, storage wiped out from
			// under it, etc.) -- distinct from "some blobs failed to delete" (handled below), where the
			// repo is at least readable and genuinely still holds data. There's nothing left here to
			// protect by refusing: insisting on a successful delete would permanently strand an
			// already-unreachable repo registered with no way to remove it. Treat "can't even tell
			// what's there" the same as "nothing is there" and fall through to unregister it.
			userLog(ctx).Warnf("repo %v: could not delete its data (%v); unregistering anyway since it's unreachable", rc.repoID, err)
		} else if failed > 0 {
			return nil, requestError(serverapi.ErrorDeleteIncomplete, fmt.Sprintf(
				"deleted %d of %d blobs; %d could not be deleted, likely held by a storage retention lock -- "+
					"the target was left registered so you can retry, or remove it without deleting data",
				deleted, deleted+failed, failed))
		}
	}

	if err := srv.disconnect(ctx, rc.repoID); err != nil {
		return nil, internalServerError(err)
	}

	if srv.options.LocalDB != nil {
		if err := srv.options.LocalDB.RemoveRepo(rc.repoID); err != nil {
			return nil, internalServerError(err)
		}

		// any source still assigned to this repo would otherwise keep a dangling assignment row -- its
		// own Remove/Unassign action could never succeed afterward, since there's no repo left to alias
		// the request to (see UnassignAllSourcesForRepo).
		if err := srv.options.LocalDB.UnassignAllSourcesForRepo(rc.repoID); err != nil {
			return nil, internalServerError(err)
		}
	}

	return &serverapi.Empty{}, nil
}

// deleteAllRepoBlobs permanently deletes every blob in dr's storage -- used only by handleReposRemove's
// ?deleteData=true path. Every blob is attempted regardless of an earlier one failing (rather than
// stopping at the first error), so a repo under a partial Object Lock retention still gets everything
// deletable removed; the caller gets an honest count either way instead of an all-or-nothing result.
func deleteAllRepoBlobs(ctx context.Context, dr repo.DirectRepository) (deleted, failed int, err error) {
	writeErr := repo.DirectWriteSession(ctx, dr, repo.WriteSessionOptions{Purpose: "deleteRepoData"}, func(ctx context.Context, dw repo.DirectRepositoryWriter) error {
		st := dw.BlobStorage()

		var ids []blob.ID
		if err := st.ListBlobs(ctx, "", func(bm blob.Metadata) error {
			ids = append(ids, bm.BlobID)
			return nil
		}); err != nil {
			return errors.Wrap(err, "listing blobs")
		}

		const deleteParallelism = 16

		var (
			mu sync.Mutex
			wg sync.WaitGroup
		)

		sem := make(chan struct{}, deleteParallelism)

		for _, id := range ids {
			sem <- struct{}{}
			wg.Add(1)

			go func(id blob.ID) {
				defer wg.Done()
				defer func() { <-sem }()

				derr := st.DeleteBlob(ctx, id)

				mu.Lock()
				defer mu.Unlock()

				if derr != nil {
					failed++
				} else {
					deleted++
				}
			}(id)
		}

		wg.Wait()

		return nil
	})

	return deleted, failed, errors.Wrap(writeErr, "deleting repo data")
}

// minStallTimeoutSeconds and maxStallTimeoutSeconds bound an explicit per-repo stall-timeout override
// (serverapi.UpdateRepoRequest.StallTimeoutSeconds), matching the range the Targets page's own field
// enforces.
const (
	minStallTimeoutSeconds = 5
	maxStallTimeoutSeconds = 600
)

// handleReposUpdate renames an already-registered repo's display name and/or sets its stall-timeout
// override. Id and config file are immutable once registered -- these are the only mutable fields in the
// registry.
func handleReposUpdate(_ context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, internalServerError(errors.New("not a *Server"))
	}

	if srv.options.LocalDB == nil {
		return nil, internalServerError(errors.New("repo registry not available"))
	}

	var req serverapi.UpdateRepoRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, unableToDecodeRequest(err)
	}

	if req.DisplayName == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, taskstore.ErrInvalidDisplayName.Error())
	}

	if req.StallTimeoutSeconds != nil {
		if v := *req.StallTimeoutSeconds; v != 0 && (v < minStallTimeoutSeconds || v > maxStallTimeoutSeconds) {
			return nil, requestError(serverapi.ErrorMalformedRequest,
				fmt.Sprintf("stall timeout must be 0 (use the default) or between %v and %v seconds", minStallTimeoutSeconds, maxStallTimeoutSeconds))
		}
	}

	ok, err := srv.options.LocalDB.UpdateRepoDisplayName(rc.repoID, req.DisplayName)
	if err != nil {
		return nil, internalServerError(err)
	}

	if !ok {
		return nil, notFoundError("repo not registered: " + rc.repoID)
	}

	if req.StallTimeoutSeconds != nil {
		if _, err := srv.options.LocalDB.UpdateRepoStallTimeout(rc.repoID, *req.StallTimeoutSeconds); err != nil {
			return nil, internalServerError(err)
		}
	}

	return &serverapi.Empty{}, nil
}

// newTargetConfigFile picks a fresh, unique repository.config path for id -- a sibling of the legacy
// repo's own config file, one file per id, never shared. Unlike the legacy repo (one hardcoded path for
// the whole process) each target after the first needs its own path chosen on the spot.
func (s *Server) newTargetConfigFile(id string) string {
	return filepath.Join(filepath.Dir(s.options.ConfigFile), "repos", id+".config")
}

// cleanupFailedTarget best-effort unwinds a partially-created target after a failure partway through
// handleReposCreate -- closing rep (if it was ever opened), disconnecting and forgetting its password,
// and removing the config file it may have written. Every step is best-effort and logged, never returned:
// the caller already has the real error to report, and a cleanup failure here must not shadow it.
func cleanupFailedTarget(ctx context.Context, opts *Options, configFile string, rep repo.Repository) {
	if rep != nil {
		if err := rep.Close(ctx); err != nil {
			userLog(ctx).Errorf("unable to close repository while cleaning up a failed target: %v", err)
		}
	}

	if err := repo.Disconnect(ctx, configFile); err != nil {
		userLog(ctx).Errorf("unable to disconnect config file while cleaning up a failed target: %v", err)
	}

	if err := opts.PasswordPersist.DeletePassword(ctx, configFile); err != nil {
		userLog(ctx).Errorf("unable to delete persisted password while cleaning up a failed target: %v", err)
	}

	if err := os.RemoveAll(filepath.Dir(configFile)); err != nil {
		userLog(ctx).Errorf("unable to remove config directory while cleaning up a failed target: %v", err)
	}
}

// handleReposCreate creates or connects a brand-new target under a server-generated id: unlike
// handleReposAdd (which only registers storage that already has a repository.config written somewhere),
// this initializes new storage when req.NewRepositoryOptions is set, or connects to already-existing
// storage otherwise -- then registers and connects the result in one request, mirroring the legacy
// handleRepoCreate/handleRepoConnect but always against a fresh id and its own dedicated config file.
func handleReposCreate(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, internalServerError(errors.New("not a *Server"))
	}

	if srv.options.LocalDB == nil {
		return nil, internalServerError(errors.New("repo registry not available"))
	}

	var req serverapi.CreateTargetRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, unableToDecodeRequest(err)
	}

	if req.DisplayName == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, taskstore.ErrInvalidDisplayName.Error())
	}

	if req.Token != "" {
		ci, password, err := repo.DecodeToken(req.Token)
		if err != nil {
			return nil, requestError(serverapi.ErrorInvalidToken, "invalid token: "+err.Error())
		}

		req.Storage = ci
		if password != "" {
			req.Password = password
		}
	}

	id := uuid.NewString()
	configFile := srv.newTargetConfigFile(id)

	if err := os.MkdirAll(filepath.Dir(configFile), 0o700); err != nil {
		return nil, internalServerError(errors.Wrap(err, "unable to create config directory"))
	}

	opts := srv.getOptions()
	connOpts := srv.getConnectOptions(req.ClientOptions)

	var (
		newRepo repo.Repository
		err     error
	)

	if req.NewRepositoryOptions != nil {
		var st blob.Storage

		st, err = blob.NewStorage(ctx, req.Storage, true)
		if err != nil {
			return nil, requestError(serverapi.ErrorStorageConnection, "unable to connect to storage: "+err.Error())
		}

		err = repo.Initialize(ctx, st, req.NewRepositoryOptions, req.Password)
		st.Close(ctx) //nolint:errcheck

		if err != nil {
			return nil, repoErrorToAPIError(err)
		}

		newRepo, err = connectAndOpen(ctx, req.Storage, req.Password, connOpts, configFile, opts)
	} else if req.APIServer != nil {
		newRepo, err = connectAPIServerAndOpen(ctx, req.APIServer, req.Password, connOpts, configFile, opts)
	} else {
		newRepo, err = connectAndOpen(ctx, req.Storage, req.Password, connOpts, configFile, opts)
	}

	if err != nil {
		cleanupFailedTarget(ctx, opts, configFile, nil)
		return nil, repoErrorToAPIError(err)
	}

	if req.NewRepositoryOptions != nil {
		if err := srv.seedNewRepo(ctx, newRepo, id); err != nil {
			cleanupFailedTarget(ctx, opts, configFile, newRepo)
			return nil, internalServerError(err)
		}
	}

	entry := taskstore.RegisteredRepo{ID: id, DisplayName: req.DisplayName, ConfigFile: configFile}

	if data, rerr := os.ReadFile(configFile); rerr != nil {
		userLog(ctx).Errorf("unable to back up repository config for %q: %v", id, rerr)
	} else {
		entry.ConfigData = data
	}

	if err := srv.options.LocalDB.AddRepo(entry); err != nil {
		cleanupFailedTarget(ctx, opts, configFile, newRepo)

		if errors.Is(err, taskstore.ErrInvalidRepoID) || errors.Is(err, taskstore.ErrRepoAlreadyRegistered) {
			return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
		}

		return nil, internalServerError(err)
	}

	if err := srv.ConnectRepo(ctx, id, newRepo); err != nil {
		cleanupFailedTarget(ctx, opts, configFile, newRepo)

		if rerr := srv.options.LocalDB.RemoveRepo(id); rerr != nil {
			userLog(ctx).Errorf("unable to roll back registry entry for %q: %v", id, rerr)
		}

		return nil, internalServerError(err)
	}

	return &serverapi.RegisteredRepoStatus{ID: id, DisplayName: req.DisplayName, ConfigFile: configFile, Connected: true}, nil
}

func handleRepoSync(_ context.Context, rc requestContext) (any, *apiError) {
	rc.srv.Refresh()

	return &serverapi.Empty{}, nil
}

func repoErrorToAPIError(err error) *apiError {
	switch {
	case errors.Is(err, repo.ErrRepositoryNotInitialized):
		return requestError(serverapi.ErrorNotInitialized, "repository not initialized")
	case errors.Is(err, repo.ErrInvalidPassword):
		return requestError(serverapi.ErrorInvalidPassword, "invalid password")
	case errors.Is(err, repo.ErrAlreadyInitialized):
		return requestError(serverapi.ErrorAlreadyInitialized, "repository already initialized")
	default:
		return internalServerError(errors.Wrap(err, "connect error"))
	}
}

// storageUsageState is one connected repo's in-memory storage-usage bookkeeping: the last computed
// result (or the one loaded from disk), and whether/when/with-what-error a recalculation is in flight.
// Kept in storageUsageByID, keyed by repo id, instead of as process-wide globals -- two repos' states
// must never be visible to, or block, each other (see storageUsageStateLocked).
type storageUsageState struct {
	cached  *serverapi.StorageUsageResponse
	running bool
	started time.Time
	err     string
}

var (
	storageUsageMu sync.Mutex
	// +checklocks:storageUsageMu
	storageUsageByID = map[string]*storageUsageState{}
)

// storageUsageStateLocked returns id's state, creating it on first use. Callers must hold storageUsageMu.
func storageUsageStateLocked(id string) *storageUsageState {
	st := storageUsageByID[id]
	if st == nil {
		st = &storageUsageState{}
		storageUsageByID[id] = st
	}

	return st
}

func storageUsageFile(dr repo.DirectRepository) string {
	return filepath.Join(filepath.Dir(dr.ConfigFilename()), "storage-usage.json")
}

// loadStorageUsageLocked returns id's last result, from memory or from disk (so it survives restarts).
func loadStorageUsageLocked(id string, dr repo.DirectRepository) *serverapi.StorageUsageResponse {
	st := storageUsageStateLocked(id)

	if st.cached != nil {
		return st.cached
	}

	b, err := os.ReadFile(storageUsageFile(dr))
	if err != nil {
		return nil
	}

	var r serverapi.StorageUsageResponse
	if json.Unmarshal(b, &r) != nil {
		return nil
	}

	st.cached = &r

	return st.cached
}

// storageUsageSnapshotLocked returns id's last result combined with the state of any calculation in
// progress for id.
func storageUsageSnapshotLocked(id string, dr repo.DirectRepository) *serverapi.StorageUsageResponse {
	var r serverapi.StorageUsageResponse

	if last := loadStorageUsageLocked(id, dr); last != nil {
		r = *last
	}

	st := storageUsageStateLocked(id)

	r.Running = st.running
	if st.running {
		r.StartedAt = st.started
	}

	r.Error = st.err

	return &r
}

// calculateStorageUsage lists all blobs in storage and sums their sizes. It runs in the background,
// independent of the request that started it, because listing can take minutes on remote storage.
func calculateStorageUsage(ctx context.Context, id string, dr repo.DirectRepository, history *taskstore.Store) {
	start := time.Now()

	var total, count int64

	err := dr.BlobReader().ListBlobs(ctx, "", func(bm blob.Metadata) error {
		total += bm.Length
		count++

		return nil
	})

	storageUsageMu.Lock()
	defer storageUsageMu.Unlock()

	st := storageUsageStateLocked(id)

	st.running = false

	if err != nil {
		st.err = err.Error()
		userLog(ctx).Errorf("unable to calculate storage usage: %v", err)

		return
	}

	st.err = ""
	st.cached = &serverapi.StorageUsageResponse{
		TotalBytes: total,
		BlobCount:  count,
		ComputedAt: clock.Now(),
		ElapsedMS:  time.Since(start).Milliseconds(),
	}

	if history != nil {
		if err := history.RecordStorageUsage(taskstore.StorageUsage{
			RepoID:     id,
			ComputedAt: st.cached.ComputedAt,
			TotalBytes: total,
			BlobCount:  count,
			ElapsedMS:  st.cached.ElapsedMS,
		}); err != nil {
			userLog(ctx).Errorf("unable to record storage usage history: %v", err)
		}
	}

	if b, err := json.Marshal(st.cached); err == nil {
		if err := atomic.WriteFile(storageUsageFile(dr), bytes.NewReader(b)); err != nil {
			userLog(ctx).Errorf("unable to save storage usage: %v", err)
		}
	}
}

// handleRepoContentStats reports live vs. pending-deletion bytes from the content index. Unlike
// handleRepoStorageUsage, it never lists blobs in storage: IterateContents reads the already-loaded index,
// so this is fast enough to run synchronously on every request instead of needing a background calculation.
func handleRepoContentStats(ctx context.Context, rc requestContext) (any, *apiError) {
	dr, ok := rc.rep.(repo.DirectRepository)
	if !ok {
		return nil, requestError(serverapi.ErrorStorageConnection, "no direct storage connection")
	}

	var live, deleted contentStatsTotals

	err := dr.ContentReader().IterateContents(ctx, content.IterateOptions{IncludeDeleted: true}, func(b content.Info) error {
		if b.Deleted {
			deleted.bytes += int64(b.PackedLength)
		} else {
			live.bytes += int64(b.PackedLength)
			live.logicalBytes += int64(b.OriginalLength)
			live.count++
		}

		return nil
	})
	if err != nil {
		return nil, internalServerError(err)
	}

	return &serverapi.ContentStatsResponse{
		TotalBytes:           live.bytes,
		LogicalBytes:         live.logicalBytes,
		PendingDeletionBytes: deleted.bytes,
		ContentCount:         live.count,
		ComputedAt:           clock.Now(),
	}, nil
}

type contentStatsTotals struct {
	bytes        int64
	logicalBytes int64
	count        int64
}

// handleRepoStorageUsage reports the total size of all blobs in repository storage.
//   - ?refresh=true starts a background calculation (unless one is already running for this repo) and
//     returns immediately.
//   - otherwise the last result is returned with Running/StartedAt describing any calculation in
//     progress, so a page opened later can pick up where it left off. Storage is never listed by the
//     request itself.
func handleRepoStorageUsage(ctx context.Context, rc requestContext) (any, *apiError) {
	dr, ok := rc.rep.(repo.DirectRepository)
	if !ok {
		return nil, requestError(serverapi.ErrorStorageConnection, "no direct storage connection")
	}

	storageUsageMu.Lock()
	defer storageUsageMu.Unlock()

	st := storageUsageStateLocked(rc.repoID)

	if rc.req.URL.Query().Get("refresh") == "true" && !st.running {
		st.running = true
		st.started = time.Now()
		st.err = ""

		go calculateStorageUsage(context.WithoutCancel(ctx), rc.repoID, dr, rc.srv.getOptions().TaskHistory)
	}

	return storageUsageSnapshotLocked(rc.repoID, dr), nil
}

// pendingDeleteByID caches, per repo id, the last PendingDeleteResponse recordPendingDeleteFromMaintenance
// stored -- there's nothing to calculate here on demand, unlike storageUsageByID, since the number only
// ever comes from a real full-maintenance run.
var (
	pendingDeleteMu sync.Mutex
	// +checklocks:pendingDeleteMu
	pendingDeleteByID = map[string]*serverapi.PendingDeleteResponse{}
)

func pendingDeleteFile(dr repo.DirectRepository) string {
	return filepath.Join(filepath.Dir(dr.ConfigFilename()), "pending-delete.json")
}

// loadPendingDeleteLocked returns id's last recorded result, from memory or from disk (so it survives
// restarts). Callers must hold pendingDeleteMu.
func loadPendingDeleteLocked(id string, dr repo.DirectRepository) *serverapi.PendingDeleteResponse {
	if r := pendingDeleteByID[id]; r != nil {
		return r
	}

	b, err := os.ReadFile(pendingDeleteFile(dr))
	if err != nil {
		return nil
	}

	var r serverapi.PendingDeleteResponse
	if json.Unmarshal(b, &r) != nil {
		return nil
	}

	pendingDeleteByID[id] = &r

	return pendingDeleteByID[id]
}

// recordPendingDelete caches a fresh pending-delete figure, computed as a byproduct of a full maintenance
// run's own delete-unreferenced-blobs step (see recordPendingDeleteFromMaintenance), never by a request.
func recordPendingDelete(ctx context.Context, id string, dr repo.DirectRepository, pendingBytes int64, computedAt time.Time) {
	pendingDeleteMu.Lock()
	defer pendingDeleteMu.Unlock()

	r := &serverapi.PendingDeleteResponse{Bytes: pendingBytes, ComputedAt: computedAt}
	pendingDeleteByID[id] = r

	if b, err := json.Marshal(r); err == nil {
		if err := atomic.WriteFile(pendingDeleteFile(dr), bytes.NewReader(b)); err != nil {
			userLog(ctx).Errorf("unable to save pending-delete: %v", err)
		}
	}
}

// handleRepoPendingDelete reports kopia's own most recent full-maintenance finding of real, verified
// garbage in storage -- see PendingDeleteResponse. Never computed by this request itself.
func handleRepoPendingDelete(ctx context.Context, rc requestContext) (any, *apiError) {
	dr, ok := rc.rep.(repo.DirectRepository)
	if !ok {
		return nil, requestError(serverapi.ErrorStorageConnection, "no direct storage connection")
	}

	pendingDeleteMu.Lock()
	defer pendingDeleteMu.Unlock()

	if r := loadPendingDeleteLocked(rc.repoID, dr); r != nil {
		return r, nil
	}

	return &serverapi.PendingDeleteResponse{}, nil
}
