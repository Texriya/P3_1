package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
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
	db, err := pgxpool.New(ctx, dsn)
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

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
