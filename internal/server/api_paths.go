package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/ospath"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/snapshot"
)

func handlePathResolve(_ context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.ResolvePathRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	return &serverapi.ResolvePathResponse{
		SourceInfo: snapshot.SourceInfo{
			Path:     filepath.Clean(ospath.ResolveUserFriendlyPath(req.Path, true)),
			Host:     rc.rep.ClientOptions().Hostname,
			UserName: rc.rep.ClientOptions().Username,
		},
	}, nil
}

// handlePathList lists the subdirectories of a path on the machine the server runs on, used to
// browse for a filesystem storage location from a plain web browser (no native file picker
// available there, unlike the Electron desktop build's window.kopiaUI.selectDirectory). Unlike
// handlePathResolve, this never touches rc.rep -- it has to work before any repository is open,
// since it's used while picking where to create or connect a brand-new target.
func handlePathList(_ context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.ListDirectoryRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	path := req.Path
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, internalServerError(errors.Wrap(err, "unable to determine home directory"))
		}

		path = home
	}

	path = filepath.Clean(ospath.ResolveUserFriendlyPath(path, true))

	dirEntries, err := os.ReadDir(path)
	if err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "unable to list directory: "+err.Error())
	}

	entries := []serverapi.DirectoryEntry{}

	for _, de := range dirEntries {
		if !de.IsDir() || strings.HasPrefix(de.Name(), ".") {
			continue
		}

		entries = append(entries, serverapi.DirectoryEntry{
			Name: de.Name(),
			Path: filepath.Join(path, de.Name()),
		})
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })

	parent := filepath.Dir(path)
	if parent == path {
		parent = ""
	}

	return &serverapi.ListDirectoryResponse{
		Path:    path,
		Parent:  parent,
		Entries: entries,
	}, nil
}

// handlePathCreate makes one new folder, req.Name, inside the existing folder req.Parent -- used by the folder
// picker when choosing where a filesystem target's storage will live. Like handlePathList it needs no open
// repository. It only ever creates a single level: the name must be a bare folder name, so it cannot be used to
// write outside Parent.
func handlePathCreate(_ context.Context, rc requestContext) (any, *apiError) {
	var req serverapi.CreateDirectoryRequest

	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return nil, requestError(serverapi.ErrorMalformedRequest, "folder name must be a single name, with no slashes")
	}

	parent := filepath.Clean(ospath.ResolveUserFriendlyPath(req.Parent, true))

	if st, err := os.Stat(parent); err != nil || !st.IsDir() {
		return nil, requestError(serverapi.ErrorPathNotFound, "the folder to create it in does not exist")
	}

	path := filepath.Join(parent, name)

	if err := os.Mkdir(path, 0o700); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "unable to create folder: "+err.Error())
	}

	return &serverapi.CreateDirectoryResponse{Path: path}, nil
}
