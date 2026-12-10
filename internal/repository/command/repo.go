package command

import (
	"context"
	"fmt"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/google/uuid"

	"github.com/MichaelRayven/go-course/internal/infra/postgres"
)

// Repository manages the processed_commands inbox table used to guarantee
// idempotent handling of at-least-once broker commands.
type Repository struct {
	pool         postgres.DBTX
	queryTimeout time.Duration
}

func New(pool postgres.DBTX, queryTimeout time.Duration) *Repository {
	return &Repository{
		pool:         pool,
		queryTimeout: queryTimeout,
	}
}

// Exists reports whether commandID has already been recorded in processed_commands.
func (r *Repository) Exists(ctx context.Context, commandID uuid.UUID) (bool, error) {
	queryCtx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()

	var exists bool
	err := postgres.ExecutorFromContext(queryCtx, r.pool).
		QueryRow(queryCtx, "SELECT EXISTS(SELECT 1 FROM processed_commands WHERE command_id = $1)", commandID).
		Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check processed command: %w", err)
	}

	return exists, nil
}

// MarkProcessed inserts commandID into processed_commands within the active
// transaction (if present in ctx). It returns true if the row was inserted,
// or false if commandID already existed (duplicate delivery).
func (r *Repository) MarkProcessed(ctx context.Context, commandID, tripID uuid.UUID, processedAt time.Time) (bool, error) {
	query, args, err := squirrel.Insert("processed_commands").
		Columns("command_id", "trip_id", "processed_at").
		Values(commandID, tripID, processedAt).
		Suffix("ON CONFLICT (command_id) DO NOTHING").
		PlaceholderFormat(squirrel.Dollar).
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build mark processed command query: %w", err)
	}

	queryCtx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()

	tag, err := postgres.ExecutorFromContext(queryCtx, r.pool).Exec(queryCtx, query, args...)
	if err != nil {
		return false, fmt.Errorf("mark processed command: %w", err)
	}

	return tag.RowsAffected() > 0, nil
}
