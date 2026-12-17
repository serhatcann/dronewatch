package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"dronewatch/internal/contracts"
	"dronewatch/internal/server/alerts"
)

var (
	ErrNotFound      = errors.New("not found")
	ErrAlertResolved = errors.New("alert is already resolved")
)

// alertColumns are the columns scanAlert reads, in its order.
const alertColumns = `id::text, drone_id, type, status, opened_at, last_breach_at, breach_count, threshold,
	trigger_value, last_value, peak_value, acknowledged_at, acknowledged_by, resolved_at, version, updated_at`

func scanAlert(row pgx.Row) (contracts.Alert, error) {
	var a contracts.Alert
	err := row.Scan(&a.ID, &a.DroneID, &a.Type, &a.Status, &a.OpenedAt, &a.LastBreachAt, &a.BreachCount, &a.Threshold,
		&a.TriggerValue, &a.LastValue, &a.PeakValue, &a.AcknowledgedAt, &a.AcknowledgedBy, &a.ResolvedAt, &a.Version, &a.UpdatedAt)
	return a, err
}

// writeAlerts stores what alerts.Evaluate decided and returns the rows as written. It runs under
// the drone's lock, with the drone's open alerts locked too, so no other ingest can open or
// change them meanwhile; the guards below are what the database enforces regardless:
//
//   - a new incident is a plain INSERT. The partial unique index allows one open incident per
//     drone and type, so a second one would fail the transaction rather than be stored.
//   - an update never writes status, so it can't undo an operator's acknowledgement.
//   - a resolution applies only to an open incident.
func writeAlerts(ctx context.Context, tx pgx.Tx, changes []alerts.Change, receivedAt time.Time) ([]contracts.Alert, error) {
	written := make([]contracts.Alert, 0, len(changes))
	for _, c := range changes {
		a := c.Alert
		var row pgx.Row
		switch {
		case c.New:
			row = tx.QueryRow(ctx, `
				INSERT INTO alerts (drone_id, type, status, opened_at, last_breach_at, breach_count, threshold,
				                    trigger_value, last_value, peak_value, resolved_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
				RETURNING `+alertColumns,
				a.DroneID, string(a.Type), string(a.Status), a.OpenedAt, a.LastBreachAt, a.BreachCount, a.Threshold,
				a.TriggerValue, a.LastValue, a.PeakValue, a.ResolvedAt, receivedAt)
		case a.Status == contracts.AlertResolved:
			row = tx.QueryRow(ctx, `
				UPDATE alerts SET status = 'RESOLVED', resolved_at = $2, last_breach_at = $3, breach_count = $4,
					last_value = $5, peak_value = $6, version = version + 1, updated_at = $7
				WHERE id = $1 AND status IN ('ACTIVE', 'ACKNOWLEDGED')
				RETURNING `+alertColumns,
				a.ID, a.ResolvedAt, a.LastBreachAt, a.BreachCount, a.LastValue, a.PeakValue, receivedAt)
		default:
			row = tx.QueryRow(ctx, `
				UPDATE alerts SET last_breach_at = $2, breach_count = $3, last_value = $4, peak_value = $5,
					version = version + 1, updated_at = $6
				WHERE id = $1 AND status IN ('ACTIVE', 'ACKNOWLEDGED')
				RETURNING `+alertColumns,
				a.ID, a.LastBreachAt, a.BreachCount, a.LastValue, a.PeakValue, receivedAt)
		}
		// No row (pgx.ErrNoRows) can't happen under the lock; if it did, the batch rolls back and
		// the agent retries it.
		stored, err := scanAlert(row)
		if err != nil {
			return nil, fmt.Errorf("write %s alert: %w", a.Type, err)
		}
		written = append(written, stored)
	}
	return written, nil
}

// AckAlert acknowledges an ACTIVE alert on behalf of operator, at time at (§3.6). changed is
// false when the alert was already ACKNOWLEDGED: acknowledging is idempotent, and the first
// operator stays on record. A RESOLVED alert gives ErrAlertResolved, an unknown one ErrNotFound.
//
// The UPDATE is conditional, so it can't overwrite a resolution: if an ingest resolves the alert
// first, the WHERE no longer matches. If the ingest holds the alert's row lock, the UPDATE waits
// for it to commit and then re-checks the WHERE against the new row.
func (s *Store) AckAlert(ctx context.Context, id, operator string, at time.Time) (a contracts.Alert, changed bool, err error) {
	a, err = scanAlert(s.pool.QueryRow(ctx, `
		UPDATE alerts SET status = 'ACKNOWLEDGED', acknowledged_at = $3, acknowledged_by = $2,
			version = version + 1, updated_at = $3
		WHERE id = $1 AND status = 'ACTIVE'
		RETURNING `+alertColumns, id, operator, at))
	if err == nil {
		return a, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return a, false, fmt.Errorf("acknowledge alert: %w", err)
	}

	// Not ACTIVE: find out why. The status can only have moved on since the UPDATE (to RESOLVED),
	// so this answer is never older than the UPDATE's.
	a, err = scanAlert(s.pool.QueryRow(ctx, `SELECT `+alertColumns+` FROM alerts WHERE id = $1`, id))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return a, false, ErrNotFound
	case err != nil:
		return a, false, fmt.Errorf("read alert: %w", err)
	case a.Status == contracts.AlertResolved:
		return a, false, ErrAlertResolved
	default:
		return a, false, nil
	}
}
