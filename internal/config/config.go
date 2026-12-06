// Package config reads the app's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // serverless images may lack /usr/share/zoneinfo
)

type Config struct {
	DatabaseURL   string // Supabase pooler URL (port 6543)
	AccessCode    string // shared code for the public leaderboard
	SessionSecret []byte // HMAC key for cookies
	AdminUser     string
	AdminPassword string
	CronSecret    string // Vercel sends "Authorization: Bearer <CRON_SECRET>"
	BaseURL       string // e.g. https://stairs.example.com, used for absolute links (optional)
	Location      *time.Location
	SecureCookies bool

	// Proof files (Phase 2). With SupabaseURL set, they go to Supabase Storage; without it,
	// to the local folder ProofDir (development only).
	SupabaseURL        string // e.g. https://<project-ref>.supabase.co
	SupabaseServiceKey string // service_role or secret key, used server-side only
	ProofDir           string

	// Personal Teams messages (Phase 4): the URL of a Teams Workflows webhook. Empty turns
	// messages off. NotifyAnyTime ignores office hours, for testing on staging only.
	TeamsWebhookURL string
	NotifyAnyTime   bool
}

func FromEnv() (*Config, error) {
	var missing []string
	get := func(key string, required bool) string {
		v := strings.TrimSpace(os.Getenv(key))
		if v == "" && required {
			missing = append(missing, key)
		}
		return v
	}

	c := &Config{
		DatabaseURL:   get("DATABASE_URL", true),
		AccessCode:    get("ACCESS_CODE", true),
		AdminUser:     get("ADMIN_USER", true),
		AdminPassword: get("ADMIN_PASSWORD", true),
		CronSecret:    get("CRON_SECRET", false),
		BaseURL:       strings.TrimRight(get("BASE_URL", false), "/"),

		SupabaseURL:        strings.TrimRight(get("SUPABASE_URL", false), "/"),
		SupabaseServiceKey: get("SUPABASE_SERVICE_ROLE_KEY", false),
		ProofDir:           get("PROOF_DIR", false),

		TeamsWebhookURL: get("TEAMS_WEBHOOK_URL", false),
		NotifyAnyTime:   get("NOTIFY_ANY_TIME", false) == "1",
	}
	if u, err := url.Parse(c.TeamsWebhookURL); c.TeamsWebhookURL != "" &&
		(err != nil || !(u.Scheme == "https" || (u.Scheme == "http" && u.Hostname() == "localhost")) || u.Host == "" ||
			u.Hostname() == "teams.microsoft.com") {
		return nil, errors.New("TEAMS_WEBHOOK_URL must be the https URL from the workflow's \"When a Teams webhook request is received\" step")
	}
	if c.SupabaseURL != "" && c.SupabaseServiceKey == "" {
		missing = append(missing, "SUPABASE_SERVICE_ROLE_KEY")
	}
	if u, err := url.Parse(c.SupabaseURL); c.SupabaseURL != "" &&
		(err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Host, ".supabase.co") || (u.Path != "" && u.Path != "/")) {
		return nil, errors.New("SUPABASE_URL must be the project URL, https://<project-ref>.supabase.co " +
			"(the project ref is the part after \"postgres.\" in DATABASE_URL), not a dashboard link")
	}
	if c.ProofDir == "" {
		c.ProofDir = ".proofs"
	}
	secret := get("SESSION_SECRET", true)
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing environment variables: %s", strings.Join(missing, ", "))
	}
	if len(secret) < 32 {
		return nil, errors.New("SESSION_SECRET must be at least 32 characters")
	}
	c.SessionSecret = []byte(secret)

	tz := get("APP_TIMEZONE", false)
	if tz == "" {
		tz = "Asia/Kuala_Lumpur"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("APP_TIMEZONE: %w", err)
	}
	c.Location = loc

	// Secure cookies everywhere except plain-http local development.
	c.SecureCookies = get("INSECURE_COOKIES", false) != "1"
	return c, nil
}
