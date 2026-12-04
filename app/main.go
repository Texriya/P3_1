package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/pprof"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	addr := env("HTTP_ADDR", ":8080")
	dsn := env("DATABASE_URL", "postgres://pricing:pricing@postgres:5432/pricing?sslmode=disable")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		log.Fatalf("parse database config: %v", err)
	}
	// Quote traffic issues a claim lookup and a quote insert. A larger pool keeps
	// these independent requests from queueing behind the pgxpool CPU-based default.
	poolConfig.MaxConns = 32
	poolConfig.MinConns = 4
	db, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		log.Fatalf("connect database: %v", err)
	}
	defer db.Close()
	if err := db.Ping(ctx); err != nil {
		log.Fatalf("ping database: %v", err)
	}
	repository := postgresPricingRepository{db: db}
	registry := NewRuleRegistry()
	active, err := repository.ActiveRules(ctx)
	if err == nil {
		registry.Activate(active)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		log.Fatalf("load active rules: %v", err)
	}
	go watchRuleUpdates(context.Background(), dsn, repository, registry)
	go runClaimSweeper(context.Background(), repository, time.Minute)

	mux := http.NewServeMux()
	(pricingAPI{repository: repository, registry: registry}).register(mux)
	if env("PPROF_ENABLED", "false") == "true" {
		registerPprof(mux)
	}
	returns := quoteReturnHandler{store: postgresReturnStore{db: db}}
	mux.HandleFunc("GET /quotes/{id}/return", returns.get)
	mux.HandleFunc("POST /quotes/{id}/return", returns.post)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "unavailable", "database": "down"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "database": "ok"})
	})

	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("pricing engine listening on %s", addr)
	log.Fatal(server.ListenAndServe())
}

func registerPprof(mux *http.ServeMux) {
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
	mux.Handle("GET /debug/pprof/allocs", pprof.Handler("allocs"))
	mux.Handle("GET /debug/pprof/block", pprof.Handler("block"))
	mux.Handle("GET /debug/pprof/goroutine", pprof.Handler("goroutine"))
	mux.Handle("GET /debug/pprof/heap", pprof.Handler("heap"))
	mux.Handle("GET /debug/pprof/mutex", pprof.Handler("mutex"))
	mux.Handle("GET /debug/pprof/threadcreate", pprof.Handler("threadcreate"))
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
