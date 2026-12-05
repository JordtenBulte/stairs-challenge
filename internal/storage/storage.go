// Package storage keeps proof photos and videos: in Supabase Storage in production, or in a
// local folder during development. Browsers upload straight to it through short-lived signed
// URLs, so large files never pass through Vercel (which limits request bodies to ~4.5 MB).
package storage

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"
)

const (
	Bucket = "proofs"

	// MaxFileBytes is the Supabase free-plan limit per file.
	MaxFileBytes = 50 << 20
	// LimitBytes is the Supabase free-plan storage quota.
	LimitBytes = 1_000_000_000
	// FullBytes is where new uploads are refused, leaving room for uploads already under way.
	FullBytes = LimitBytes * 9 / 10
)

var ErrNotFound = errors.New("file not found")

type Object struct {
	Path        string
	Size        int64
	ContentType string
	Created     time.Time
}

type Storage interface {
	// UploadURL returns a URL the browser can PUT one file to (multipart form, file under "").
	UploadURL(ctx context.Context, path string) (string, error)
	// ViewURLs returns short-lived URLs to show files, keyed by path. Missing files are left out.
	ViewURLs(ctx context.Context, paths []string, ttl time.Duration) (map[string]string, error)
	Stat(ctx context.Context, path string) (Object, error)
	Delete(ctx context.Context, paths []string) error
	List(ctx context.Context) ([]Object, error)
	// Origin is the scheme://host the browser talks to, for the Content-Security-Policy;
	// empty when that is this server itself.
	Origin() string
}

// Types maps the content types accepted as proof to file extensions.
var Types = map[string]string{
	"image/jpeg":      ".jpg",
	"image/png":       ".png",
	"image/webp":      ".webp",
	"image/heic":      ".heic",
	"image/heif":      ".heif",
	"video/mp4":       ".mp4",
	"video/quicktime": ".mov",
	"video/webm":      ".webm",
}

func IsVideo(contentType string) bool { return strings.HasPrefix(contentType, "video/") }

// TypeOf returns the content type for a stored file, from its extension.
func TypeOf(p string) string {
	ext := strings.ToLower(path.Ext(p))
	for t, e := range Types {
		if e == ext {
			return t
		}
	}
	return "application/octet-stream"
}

// Usage sums the size of all stored files.
func Usage(ctx context.Context, s Storage) (int64, error) {
	objs, err := s.List(ctx)
	var total int64
	for _, o := range objs {
		total += o.Size
	}
	return total, err
}
