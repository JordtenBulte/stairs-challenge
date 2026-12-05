package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Local keeps proof files in a folder and serves them itself, mimicking Supabase's signed URLs.
// For development only: Vercel's file system is read-only and not shared between instances.
type Local struct {
	dir    string
	secret []byte
	prefix string // URL path prefix the handler is mounted on
}

func NewLocal(dir string, secret []byte) *Local {
	return &Local{dir: dir, secret: secret, prefix: "/dev-storage/"}
}

func (l *Local) Origin() string { return "" }

// Prefix is the URL path to mount Handler on.
func (l *Local) Prefix() string { return l.prefix }

func (l *Local) sign(method, p string, exp int64) string {
	mac := hmac.New(sha256.New, l.secret)
	mac.Write([]byte("storage|" + method + "|" + p + "|" + strconv.FormatInt(exp, 10)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (l *Local) signedURL(method, p string, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Unix()
	q := url.Values{"exp": {strconv.FormatInt(exp, 10)}, "sig": {l.sign(method, p, exp)}}
	return l.prefix + p + "?" + q.Encode()
}

func (l *Local) file(p string) (string, error) {
	clean := filepath.Clean("/" + p)
	if clean == "/" || strings.Contains(p, "..") {
		return "", ErrNotFound
	}
	return filepath.Join(l.dir, filepath.FromSlash(clean)), nil
}

func (l *Local) UploadURL(ctx context.Context, p string) (string, error) {
	return l.signedURL(http.MethodPut, p, 2*time.Hour), nil
}

func (l *Local) ViewURLs(ctx context.Context, paths []string, ttl time.Duration) (map[string]string, error) {
	out := map[string]string{}
	for _, p := range paths {
		if _, err := l.Stat(ctx, p); err == nil {
			out[p] = l.signedURL(http.MethodGet, p, ttl)
		}
	}
	return out, nil
}

func (l *Local) Stat(ctx context.Context, p string) (Object, error) {
	f, err := l.file(p)
	if err != nil {
		return Object{}, err
	}
	st, err := os.Stat(f)
	if errors.Is(err, fs.ErrNotExist) {
		return Object{}, ErrNotFound
	}
	if err != nil {
		return Object{}, err
	}
	return Object{Path: p, Size: st.Size(), ContentType: TypeOf(p), Created: st.ModTime()}, nil
}

func (l *Local) Delete(ctx context.Context, paths []string) error {
	for _, p := range paths {
		f, err := l.file(p)
		if err != nil {
			continue
		}
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (l *Local) List(ctx context.Context) ([]Object, error) {
	var out []Object
	err := filepath.WalkDir(l.dir, func(f string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(l.dir, f)
		if err != nil {
			return err
		}
		o, err := l.Stat(ctx, filepath.ToSlash(rel))
		if err == nil {
			out = append(out, o)
		}
		return nil
	})
	return out, err
}

// Handler serves signed GETs and accepts signed PUTs (multipart form, the file under any name).
func (l *Local) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, l.prefix)
		exp, _ := strconv.ParseInt(r.URL.Query().Get("exp"), 10, 64)
		method := r.Method
		if method == http.MethodHead {
			method = http.MethodGet
		}
		if time.Now().Unix() > exp || !hmac.Equal([]byte(r.URL.Query().Get("sig")), []byte(l.sign(method, p, exp))) {
			http.Error(w, "invalid signature", http.StatusForbidden)
			return
		}
		f, err := l.file(p)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			w.Header().Set("Content-Type", TypeOf(p))
			http.ServeFile(w, r, f)
		case http.MethodPut:
			// Like Supabase: a multipart form with the file in a part that has a file name
			// (supabase-js leaves the field name empty, which ParseMultipartForm would skip).
			r.Body = http.MaxBytesReader(w, r.Body, MaxFileBytes+1<<20)
			mr, err := r.MultipartReader()
			if err != nil {
				http.Error(w, "not a multipart form", http.StatusBadRequest)
				return
			}
			for {
				part, err := mr.NextPart()
				if err != nil {
					http.Error(w, "no file", http.StatusBadRequest)
					return
				}
				if part.FileName() == "" {
					continue
				}
				if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				dst, err := os.OpenFile(f, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
				if err != nil {
					http.Error(w, "already uploaded", http.StatusConflict)
					return
				}
				_, err = io.Copy(dst, part)
				dst.Close()
				if err != nil {
					os.Remove(f)
					http.Error(w, "upload failed or too large", http.StatusRequestEntityTooLarge)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"Key":"`+Bucket+"/"+p+`"}`)
				return
			}
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}
