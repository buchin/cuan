package db

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsUniqueConstraintError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "unrelated error", err: errors.New("connection refused"), want: false},
		{name: "pg unique violation", err: fmt.Errorf("insert failed: %w", &pgconn.PgError{Code: "23505"}), want: true},
		{name: "pg foreign key violation", err: &pgconn.PgError{Code: "23503"}, want: false},
		{name: "sqlite unique constraint", err: errors.New("constraint failed: UNIQUE constraint failed: agents.id"), want: true},
		{name: "duplicate key message", err: errors.New("pq: duplicate key value violates constraint"), want: true},
		{name: "raw 23505 code", err: errors.New("ERROR: SQLSTATE 23505"), want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isUniqueConstraintError(tc.err); got != tc.want {
				t.Fatalf("isUniqueConstraintError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
