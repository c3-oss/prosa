package auth

import (
	"context"
	"crypto/rand"
	"errors"

	"github.com/jackc/pgx/v5"
)

// NewRunKey makes the credential of an agent for one message.
func NewRunKey() string { return "prun_" + rand.Text() }

// RunFromBearer finds the run that a key belongs to. A key ends with its
// message, and with the card or its board.
func (s *Service) RunFromBearer(ctx context.Context, key string) (RunCaller, error) {
	var c RunCaller
	err := s.Pool.QueryRow(ctx, `
		SELECT r.id, m.id, r.agent_id, v.name, c.id, c.board_id, m.freedom
		FROM run_keys k
		JOIN run_messages m ON m.id = k.message_id
		JOIN runs r ON r.id = k.run_id
		JOIN agent_versions v ON v.agent_id = r.agent_id AND v.version = r.agent_version
		JOIN cards c ON c.id = r.card_id
		JOIN boards b ON b.id = c.board_id
		WHERE k.hash = $1 AND m.outcome = '' AND c.removed_at IS NULL AND b.removed_at IS NULL
	`, HashBearer(key)).Scan(&c.Run, &c.Message, &c.Agent, &c.Name, &c.Card, &c.Board, &c.Freedom)
	if errors.Is(err, pgx.ErrNoRows) {
		return RunCaller{}, errors.New("this turn is over, so the board is closed to it")
	}
	return c, err
}
