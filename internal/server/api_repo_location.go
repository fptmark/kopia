package server

import (
	"fmt"

	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/blob/azure"
	"github.com/kopia/kopia/repo/blob/b2"
	"github.com/kopia/kopia/repo/blob/filesystem"
	"github.com/kopia/kopia/repo/blob/gcs"
	"github.com/kopia/kopia/repo/blob/rclone"
	"github.com/kopia/kopia/repo/blob/s3"
	"github.com/kopia/kopia/repo/blob/sftp"
	"github.com/kopia/kopia/repo/blob/webdav"
)

// blobConnectionLocation renders where ci actually points -- a path, a bucket, a host -- for display
// in the UI next to a target's name, instead of the client identity (username@hostname) that used to
// show there. Never parsed back; purely cosmetic.
func blobConnectionLocation(ci blob.ConnectionInfo) string {
	switch cfg := ci.Config.(type) {
	case *filesystem.Options:
		return cfg.Path

	case *s3.Options:
		return "s3://" + cfg.BucketName

	case *gcs.Options:
		return "gcs://" + cfg.BucketName

	case *b2.Options:
		return "b2://" + cfg.BucketName

	case *azure.Options:
		return "azure://" + cfg.Container

	case *sftp.Options:
		host := cfg.Host
		if cfg.Port != 0 && cfg.Port != 22 { //nolint:mnd
			host = fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
		}

		if cfg.Username != "" {
			host = cfg.Username + "@" + host
		}

		return "sftp://" + host + cfg.Path

	case *webdav.Options:
		return cfg.URL

	case *rclone.Options:
		return "rclone://" + cfg.RemotePath

	default:
		return ""
	}
}
