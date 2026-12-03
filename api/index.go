// Package handler is the Vercel serverless entry point. vercel.json rewrites every path here;
// routing happens in internal/app. Vercel requires a non-main package exporting Handler.
package handler

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"stairs-challenge/internal/app"
	"stairs-challenge/internal/config"
	"stairs-challenge/internal/store"
)

var (
	once    sync.Once
	h       http.Handler
	initErr error
)

// setup runs once per warm function instance, so the DB pool is reused between requests.
func setup() {
	cfg, err := config.FromEnv()
	if err != nil {
		initErr = err
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		initErr = err
		return
	}
	h, initErr = app.New(cfg, db)
}

func Handler(w http.ResponseWriter, r *http.Request) {
	once.Do(setup)
	if initErr != nil {
		slog.Error("startup failed", "err", initErr)
		http.Error(w, "The app is not configured correctly. Check the server logs.", http.StatusInternalServerError)
		return
	}
	h.ServeHTTP(w, r)
}
