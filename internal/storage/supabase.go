package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Querier runs SQL. Supabase keeps Storage's file list in the storage.objects table, which is
// faster to read than listing folders over the API.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

type Supabase struct {
	base   string // https://<ref>.supabase.co
	key    string
	db     Querier
	client *http.Client

	mu          sync.Mutex
	bucketReady bool
}

func NewSupabase(baseURL, serviceKey string, db Querier) *Supabase {
	return &Supabase{base: strings.TrimRight(baseURL, "/"), key: serviceKey, db: db,
		client: &http.Client{Timeout: 20 * time.Second}}
}

func (s *Supabase) Origin() string { return s.base }

func (s *Supabase) api(ctx context.Context, method, p string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+"/storage/v1"+p, rd)
	if err != nil {
		return err
	}
	req.Header.Set("apikey", s.key)
	// New secret keys (sb_secret_…) aren't JWTs and belong only in the apikey header;
	// the legacy service_role key is a JWT and also goes in Authorization.
	if !strings.HasPrefix(s.key, "sb_") {
		req.Header.Set("Authorization", "Bearer "+s.key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return &apiError{Status: resp.StatusCode, Body: string(data)}
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

type apiError struct {
	Status int
	Body   string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("supabase storage: HTTP %d: %s", e.Status, e.Body)
}

// ensureBucket creates the private proofs bucket the first time it's needed.
func (s *Supabase) ensureBucket(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bucketReady {
		return nil
	}
	types := make([]string, 0, len(Types))
	for t := range Types {
		types = append(types, t)
	}
	err := s.api(ctx, http.MethodPost, "/bucket", map[string]any{
		"id": Bucket, "name": Bucket, "public": false,
		"file_size_limit": MaxFileBytes, "allowed_mime_types": types,
	}, nil)
	var ae *apiError
	if errors.As(err, &ae) && (ae.Status == http.StatusConflict || strings.Contains(strings.ToLower(ae.Body), "exist")) {
		err = nil
	}
	if err == nil {
		s.bucketReady = true
	}
	return err
}

func objectPath(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return Bucket + "/" + strings.Join(parts, "/")
}

func (s *Supabase) UploadURL(ctx context.Context, p string) (string, error) {
	if err := s.ensureBucket(ctx); err != nil {
		return "", err
	}
	var out struct {
		URL string `json:"url"`
	}
	if err := s.api(ctx, http.MethodPost, "/object/upload/sign/"+objectPath(p), map[string]any{}, &out); err != nil {
		return "", err
	}
	if !strings.Contains(out.URL, "token=") {
		return "", errors.New("supabase storage: no upload token returned")
	}
	return s.base + "/storage/v1" + out.URL, nil
}

func (s *Supabase) ViewURLs(ctx context.Context, paths []string, ttl time.Duration) (map[string]string, error) {
	out := map[string]string{}
	if len(paths) == 0 {
		return out, nil
	}
	var res []struct {
		Path      string  `json:"path"`
		SignedURL *string `json:"signedURL"`
	}
	err := s.api(ctx, http.MethodPost, "/object/sign/"+Bucket,
		map[string]any{"expiresIn": int(ttl.Seconds()), "paths": paths}, &res)
	if err != nil {
		return out, err
	}
	for _, r := range res {
		if r.SignedURL != nil && *r.SignedURL != "" {
			out[r.Path] = s.base + "/storage/v1" + *r.SignedURL
		}
	}
	return out, nil
}

func (s *Supabase) Delete(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	return s.api(ctx, http.MethodDelete, "/object/"+Bucket, map[string]any{"prefixes": paths}, nil)
}

const objectsSQL = `
	select name, coalesce((metadata->>'size')::bigint, 0), coalesce(metadata->>'mimetype', ''), created_at
	from storage.objects
	where bucket_id = $1`

func (s *Supabase) list(ctx context.Context, where string, args ...any) ([]Object, error) {
	rows, err := s.db.Query(ctx, objectsSQL+where, append([]any{Bucket}, args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Object, error) {
		var o Object
		err := r.Scan(&o.Path, &o.Size, &o.ContentType, &o.Created)
		return o, err
	})
}

func (s *Supabase) List(ctx context.Context) ([]Object, error) { return s.list(ctx, "") }

func (s *Supabase) Stat(ctx context.Context, p string) (Object, error) {
	objs, err := s.list(ctx, " and name = $2", p)
	if err != nil {
		return Object{}, err
	}
	if len(objs) == 0 {
		return Object{}, ErrNotFound
	}
	return objs[0], nil
}
