package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/authara-org/authara/internal/domain"
	"github.com/google/uuid"
)

type AdminAuditEventFilter struct {
	ActorUserID  *uuid.UUID
	TargetUserID *uuid.UUID
	Action       string
	TargetEmail  string
	Limit        int
	Offset       int
}

const adminAuditEventColumns = `
	id,
	created_at,
	actor_user_id,
	action,
	target_user_id,
	target_email,
	metadata,
	ip,
	user_agent
`

func scanAdminAuditEvent(row rowScanner, event *domain.AdminAuditEvent) error {
	return row.Scan(
		&event.ID,
		&event.CreatedAt,
		&event.ActorUserID,
		&event.Action,
		&event.TargetUserID,
		&event.TargetEmail,
		&event.Metadata,
		&event.IP,
		&event.UserAgent,
	)
}

func scanAdminAuditEventWithActorEmail(row rowScanner, event *domain.AdminAuditEvent) error {
	return row.Scan(
		&event.ID,
		&event.CreatedAt,
		&event.ActorUserID,
		&event.Action,
		&event.TargetUserID,
		&event.TargetEmail,
		&event.Metadata,
		&event.IP,
		&event.UserAgent,
		&event.ActorEmail,
	)
}

func (s *Store) CreateAdminAuditEvent(ctx context.Context, event domain.AdminAuditEvent) (domain.AdminAuditEvent, error) {
	if len(event.Metadata) == 0 {
		event.Metadata = json.RawMessage(`{}`)
	}

	if err := scanAdminAuditEvent(s.queryRow(ctx, `
		INSERT INTO admin_audit_events (
			actor_user_id,
			action,
			target_user_id,
			target_email,
			metadata,
			ip,
			user_agent
		)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7)
		RETURNING `+adminAuditEventColumns,
		event.ActorUserID,
		event.Action,
		event.TargetUserID,
		event.TargetEmail,
		event.Metadata,
		event.IP,
		event.UserAgent,
	), &event); err != nil {
		return domain.AdminAuditEvent{}, err
	}

	return event, nil
}

func (s *Store) ListAdminAuditEvents(ctx context.Context, filter AdminAuditEventFilter) ([]domain.AdminAuditEvent, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	rows, err := s.queryRows(ctx, `
		SELECT
			audit.id,
			audit.created_at,
			audit.actor_user_id,
			audit.action,
			audit.target_user_id,
			audit.target_email,
			audit.metadata,
			audit.ip,
			audit.user_agent,
			actor.email
		FROM admin_audit_events AS audit
		LEFT JOIN users AS actor ON actor.id = audit.actor_user_id
		WHERE ($1::uuid IS NULL OR audit.actor_user_id = $1)
		  AND ($2::uuid IS NULL OR audit.target_user_id = $2)
		  AND ($3 = '' OR audit.action = $3)
		  AND ($4 = '' OR audit.target_email = $4)
		ORDER BY audit.created_at DESC, audit.id DESC
		LIMIT $5 OFFSET $6
	`, filter.ActorUserID, filter.TargetUserID, filter.Action, filter.TargetEmail, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.AdminAuditEvent, 0)
	for rows.Next() {
		var event domain.AdminAuditEvent
		if err := scanAdminAuditEventWithActorEmail(rows, &event); err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return out, nil
}

// Keep the owner claim as a durable record that prevents reopening setup.
func (s *Store) DeleteAdminAuditEventsBefore(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	res, err := s.exec(ctx, `
		WITH oldest AS (
			SELECT id
			FROM admin_audit_events
			WHERE created_at < $1 AND action <> 'installation.claimed'
			ORDER BY created_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT $2
		)
		DELETE FROM admin_audit_events AS event
		USING oldest
		WHERE event.id = oldest.id
	`, cutoff, batchSize)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
