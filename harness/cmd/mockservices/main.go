package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /branches/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/branches/")
		write(w, map[string]any{"id": id, "currency": "INR", "active": true})
	})
	mux.HandleFunc("GET /tills/", func(w http.ResponseWriter, r *http.Request) {
		branch := strings.TrimPrefix(r.URL.Path, "/tills/")
		write(w, map[string]any{"id": "till-" + branch, "branch_id": branch, "open": true})
	})
	mux.HandleFunc("GET /customers/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/customers/")
		write(w, map[string]any{"id": id, "visits_this_month": 3, "active": true})
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { write(w, map[string]string{"status": "ok"}) })
	server := &http.Server{Addr: env("MOCK_ADDR", ":8090"), Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	_ = server.ListenAndServe()
}

func write(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
