package server

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/cache"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/repo/object"
	"github.com/kopia/kopia/snapshot/snapshotfs"
)

// openedFilesDir holds the files taken out of snapshots to be opened. It is emptied the first time it is used after
// the server starts, so nothing piles up from one run to the next.
//
//nolint:gochecknoglobals
var (
	openedFilesDir  = filepath.Join(os.TempDir(), "kopia-opened-files")
	openedFilesOnce sync.Once
)

// openRequest is what the UI asks for: a file of a snapshot, by object ID and name, opened in its application or
// shown in the file manager.
type openRequest struct {
	Name   string `json:"name"`
	Reveal bool   `json:"reveal"`
}

// notOpenedDirectly are the kinds of file the machine would run rather than show. They can still be shown in the
// file manager, but are never started from here.
//
//nolint:gochecknoglobals
var notOpenedDirectly = map[string]bool{
	".app": true, ".bat": true, ".cmd": true, ".command": true, ".com": true, ".dmg": true, ".exe": true,
	".jar": true, ".js": true, ".jse": true, ".lnk": true, ".msi": true, ".pkg": true, ".ps1": true,
	".scr": true, ".sh": true, ".vbs": true, ".workflow": true, ".terminal": true, ".webloc": true,
}

// extractForOpening copies one snapshot file into a folder of its own under dir and returns its path. Only the last
// element of name is used, so a name can never reach outside that folder. The file is not made executable.
func extractForOpening(dir string, oid object.ID, name string, r io.Reader) (string, error) {
	base := filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if base == "." || base == ".." || base == "/" || base == "" {
		base = oid.String()
	}

	folder := filepath.Join(dir, oid.String())
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", errors.Wrap(err, "unable to create folder for the file")
	}

	path := filepath.Join(folder, base)

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec
	if err != nil {
		return "", errors.Wrap(err, "unable to create the file")
	}

	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		return "", errors.Wrap(err, "unable to read the file from the snapshot")
	}

	return path, errors.Wrap(f.Close(), "unable to write the file")
}

func handleObjectOpen(ctx context.Context, rc requestContext) (any, *apiError) {
	oid, err := object.ParseID(rc.muxVar("objectID"))
	if err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "invalid object ID")
	}

	if snapshotfs.IsDirectoryID(oid) {
		return nil, requestError(serverapi.ErrorMalformedRequest, "a folder cannot be opened this way")
	}

	req := &openRequest{}
	if len(rc.body) > 0 {
		if err := json.Unmarshal(rc.body, req); err != nil {
			return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
		}
	}

	if !req.Reveal && notOpenedDirectly[strings.ToLower(filepath.Ext(req.Name))] {
		return nil, requestError(serverapi.ErrorMalformedRequest, "a program or script is not started from here: use Show in folder instead")
	}

	openedFilesOnce.Do(func() { _ = os.RemoveAll(openedFilesDir) })

	obj, err := rc.rep.OpenObject(cache.WithBypassFileData(ctx), oid)
	if err != nil {
		return nil, internalServerError(err)
	}

	defer obj.Close() //nolint:errcheck

	path, err := extractForOpening(openedFilesDir, oid, req.Name, obj)
	if err != nil {
		return nil, internalServerError(err)
	}

	show := openFile
	if req.Reveal {
		show = revealFile
	}

	if err := show(path); err != nil {
		return nil, internalServerError(err)
	}

	return &serverapi.Empty{}, nil
}
