package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"dronewatch/internal/contracts"
	"dronewatch/internal/server/commands"
)

// ErrCommandEnded means a command is already COMPLETED, FAILED or TIMED_OUT, in a different
// status than an ack asked for.
var ErrCommandEnded = errors.New("command has already ended")

// maxTimeOutsPerSweep bounds one sweep's work; whatever is left over goes in the next sweep.
const maxTimeOutsPerSweep = 1000

// commandColumns are the columns scanCommand reads, in its order.
const commandColumns = `id::text, drone_id, type, params, status, created_at, delivered_at, completed_at,
	expires_at, error, version, updated_at`

func scanCommand(row pgx.Row) (contracts.Command, error) {
	var c contracts.Command
	err := row.Scan(&c.ID, &c.DroneID, &c.Type, &c.Params, &c.Status, &c.CreatedAt, &c.DeliveredAt, &c.CompletedAt,
		&c.ExpiresAt, &c.Error, &c.Version, &c.UpdatedAt)
	return c, err
}

func collectCommands(rows pgx.Rows) ([]contracts.Command, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.Command, error) {
		return scanCommand(row)
	})
}

// statusList is a status list as a parameter for `status = ANY($n)`.
func statusList(ss []contracts.CommandStatus) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = string(s)
	}
	return out
}

// CreateCommand stores a new PENDING command for drone, created at `at` and to be delivered by
// expiresAt, and returns it with created true. key is the request's Idempotency-Key, which is
// UNIQUE: if a command with this key exists, it returns that one, unchanged, with created
// false. An unknown drone gives ErrNotFound.
//
// Two requests with the same key can't both insert. The second INSERT waits on the first's
// uncommitted index entry, then does nothing, and the SELECT that follows sees the first's row.
func (s *Store) CreateCommand(ctx context.Context, drone, key string, typ contracts.CommandType,
	params json.RawMessage, at, expiresAt time.Time,
) (c contracts.Command, created bool, err error) {
	c, err = scanCommand(s.pool.QueryRow(ctx, `
		INSERT INTO commands (drone_id, type, params, status, idempotency_key, created_at, expires_at, updated_at)
		VALUES ($1, $2, $3, 'PENDING', $4, $5, $6, $5)
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING `+commandColumns,
		drone, string(typ), string(params), key, at, expiresAt))
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return c, true, nil
	case errors.As(err, &pgErr) && pgErr.Code == "23503": // foreign_key_violation: no such drone
		return c, false, ErrNotFound
	case !errors.Is(err, pgx.ErrNoRows):
		return c, false, fmt.Errorf("insert command: %w", err)
	}
	c, err = scanCommand(s.pool.QueryRow(ctx, `SELECT `+commandColumns+` FROM commands WHERE idempotency_key = $1`, key))
	if err != nil {
		return c, false, fmt.Errorf("read command by idempotency key: %w", err)
	}
	return c, false, nil
}

// PendingCommands returns up to limit of drone's PENDING commands whose delivery deadline is
// after now, oldest first. A command stays PENDING until the agent acknowledges it, so a poll
// response that was lost is simply returned again by the next poll.
func (s *Store) PendingCommands(ctx context.Context, drone string, now time.Time, limit int) ([]contracts.Command, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+commandColumns+` FROM commands
		WHERE drone_id = $1 AND status = 'PENDING' AND expires_at > $2
		ORDER BY created_at
		LIMIT $3`, drone, now, limit)
	if err != nil {
		return nil, fmt.Errorf("query pending commands: %w", err)
	}
	cmds, err := collectCommands(rows)
	if err != nil {
		return nil, fmt.Errorf("scan pending commands: %w", err)
	}
	return cmds, nil
}

// AckCommand applies an agent's ack, received at `at` (§3.6). DELIVERED starts the result
// deadline, execDeadline; COMPLETED and FAILED record the result and errMsg. It returns the
// command, and changed false when it already had that status (a repeated ack). A command that
// has already ended in another status gives ErrCommandEnded; an unknown one ErrNotFound.
//
// The UPDATE applies only from a status that commands.From allows. If an ack and the sweeper
// race, one of them commits first and the other's WHERE no longer matches the row.
func (s *Store) AckCommand(ctx context.Context, id string, status contracts.CommandStatus, errMsg *string,
	at, execDeadline time.Time,
) (c contracts.Command, changed bool, err error) {
	from := statusList(commands.From(status))
	if status == contracts.CommandDelivered {
		c, err = scanCommand(s.pool.QueryRow(ctx, `
			UPDATE commands SET status = 'DELIVERED', delivered_at = $2, expires_at = $3,
				version = version + 1, updated_at = $2
			WHERE id = $1 AND status = ANY($4)
			RETURNING `+commandColumns, id, at, execDeadline, from))
	} else {
		c, err = scanCommand(s.pool.QueryRow(ctx, `
			UPDATE commands SET status = $2, delivered_at = COALESCE(delivered_at, $3), completed_at = $3,
				error = $4, version = version + 1, updated_at = $3
			WHERE id = $1 AND status = ANY($5)
			RETURNING `+commandColumns, id, string(status), at, errMsg, from))
	}
	if err == nil {
		return c, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return c, false, fmt.Errorf("acknowledge command: %w", err)
	}

	// Not applied: find out why. Statuses only move forward, so this read is never older than
	// what the UPDATE saw. A command not in a status From allows is either already in the
	// requested one, or has ended in another.
	c, err = scanCommand(s.pool.QueryRow(ctx, `SELECT `+commandColumns+` FROM commands WHERE id = $1`, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return c, false, ErrNotFound
	case err != nil:
		return c, false, fmt.Errorf("read command: %w", err)
	case c.Status == status:
		return c, false, nil
	default:
		return c, false, ErrCommandEnded
	}
}

// TimeOutCommands moves to TIMED_OUT the commands whose deadline is at or before now, at most
// maxTimeOutsPerSweep of them, and returns them. error says which deadline passed.
//
// The subquery locks the rows it picks, and SKIP LOCKED passes over a row an ack is changing
// right now; the next sweep looks at it again. FOR UPDATE re-checks the WHERE against a row
// that was changed since the query began, so a command that has just been acknowledged into a
// final status is left alone.
func (s *Store) TimeOutCommands(ctx context.Context, now time.Time) ([]contracts.Command, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE commands SET status = 'TIMED_OUT', version = version + 1, updated_at = $1,
			error = CASE status WHEN 'PENDING' THEN 'not delivered before the deadline'
			                    ELSE 'no result before the deadline' END
		WHERE id IN (
			SELECT id FROM commands
			WHERE status = ANY($2) AND expires_at <= $1
			ORDER BY expires_at
			LIMIT $3
			FOR UPDATE SKIP LOCKED)
		RETURNING `+commandColumns,
		now, statusList(commands.From(contracts.CommandTimedOut)), maxTimeOutsPerSweep)
	if err != nil {
		return nil, fmt.Errorf("time out commands: %w", err)
	}
	cmds, err := collectCommands(rows)
	if err != nil {
		return nil, fmt.Errorf("time out commands: %w", err)
	}
	return cmds, nil
}
