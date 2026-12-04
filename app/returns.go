package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ReturnStore interface {
	LoadAllocations(context.Context, string) ([]LineAllocation, error)
	RecordReturns(context.Context, string, []ReturnedLine) ([]ReturnedLine, error)
	ListReturns(context.Context, string) ([]ReturnedLine, error)
}

type quoteReturnHandler struct{ store ReturnStore }

func (h quoteReturnHandler) get(w http.ResponseWriter, r *http.Request) {
	if _, err := h.store.LoadAllocations(r.Context(), r.PathValue("id")); err != nil {
		writeReturnError(w, err)
		return
	}
	returned, err := h.store.ListReturns(r.Context(), r.PathValue("id"))
	if err != nil {
		writeReturnError(w, err)
		return
	}
	writeReturnSummary(w, returned)
}

func (h quoteReturnHandler) post(w http.ResponseWriter, r *http.Request) {
	var request struct {
		LineIDs []string `json:"line_ids"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.LineIDs == nil {
		http.Error(w, "body must contain line_ids", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	allocations, err := h.store.LoadAllocations(r.Context(), id)
	if err != nil {
		writeReturnError(w, err)
		return
	}
	requested, err := ReturnRefund(allocations, request.LineIDs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	returned, err := h.store.RecordReturns(r.Context(), id, requested)
	if err != nil {
		writeReturnError(w, err)
		return
	}
	writeReturnSummary(w, returned)
}

func writeReturnSummary(w http.ResponseWriter, returned []ReturnedLine) {
	summary := ReturnSummary{Returned: returned}
	for _, line := range returned {
		summary.TotalRefund += line.Refund
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(summary)
}

func writeReturnError(w http.ResponseWriter, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "quote not found", http.StatusNotFound)
		return
	}
	http.Error(w, "return processing failed", http.StatusInternalServerError)
}

type postgresReturnStore struct{ db *pgxpool.Pool }

func (s postgresReturnStore) LoadAllocations(ctx context.Context, quoteID string) ([]LineAllocation, error) {
	var raw []byte
	if err := s.db.QueryRow(ctx, `SELECT line_allocations FROM quotes WHERE id = $1`, quoteID).Scan(&raw); err != nil {
		return nil, err
	}
	var allocations []LineAllocation
	if err := json.Unmarshal(raw, &allocations); err != nil {
		return nil, err
	}
	return allocations, nil
}

func (s postgresReturnStore) RecordReturns(ctx context.Context, quoteID string, lines []ReturnedLine) ([]ReturnedLine, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	for _, line := range lines {
		_, err = tx.Exec(ctx, `INSERT INTO quote_returns (quote_id, line_id, refund_amount) VALUES ($1, $2, $3) ON CONFLICT (quote_id, line_id) DO NOTHING`, quoteID, line.LineID, line.Refund)
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.ListReturns(ctx, quoteID)
}

func (s postgresReturnStore) ListReturns(ctx context.Context, quoteID string) ([]ReturnedLine, error) {
	rows, err := s.db.Query(ctx, `SELECT line_id, refund_amount FROM quote_returns WHERE quote_id = $1 ORDER BY line_id`, quoteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []ReturnedLine
	for rows.Next() {
		var line ReturnedLine
		if err := rows.Scan(&line.LineID, &line.Refund); err != nil {
			return nil, err
		}
		result = append(result, line)
	}
	return result, rows.Err()
}
