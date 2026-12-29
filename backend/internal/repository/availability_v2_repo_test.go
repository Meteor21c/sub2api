package repository

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestAvailabilityVisionTurnStoresDigestButDoesNotReturnItToTheClient(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewAvailabilityV2Repository(db)
	digest := strings.Repeat("a", 64)
	for _, tc := range []struct{ id, digest string }{{"vision-turn", digest}, {"text-turn", ""}} {
		mock.ExpectQuery(`INSERT INTO availability_turns .*input_image_digest`).
			WithArgs(int64(7), int64(12), "test prompt", tc.id, tc.digest).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "conversation_id", "prompt", "content", "status", "created_at",
				"completed_at", "first_response_ms", "total_ms", "error_message", "input_image_digest", "token_usage", "output_images",
			}).AddRow(42, 12, "test prompt", "", "running", time.Now(), nil, nil, nil, "", tc.digest, nil, nil))
		turn, created, err := repo.CreateTurn(context.Background(), 7, 12, "test prompt", tc.id, tc.digest)
		require.NoError(t, err)
		require.True(t, created)
		require.Equal(t, tc.digest, turn.ImageDigest)
		require.Equal(t, tc.digest != "", turn.HasImage)
		wire, err := json.Marshal(turn)
		require.NoError(t, err)
		require.NotContains(t, string(wire), digest)
		if tc.digest != "" {
			require.Contains(t, string(wire), `"has_image":true`)
		} else {
			require.NotContains(t, string(wire), "has_image")
		}
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAvailabilityDeleteExpiredConversationsCascadesChildrenInTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewAvailabilityV2Repository(db)

	cutoff := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id FROM availability_conversations WHERE updated_at < \$1 ORDER BY updated_at ASC, id ASC LIMIT \$2`).
		WithArgs(cutoff, 100).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11).AddRow(12))
	mock.ExpectExec(`DELETE FROM availability_events WHERE turn_id IN \(SELECT id FROM availability_turns WHERE conversation_id = ANY\(\$1\)\)`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 50))
	mock.ExpectExec(`DELETE FROM availability_attempts WHERE conversation_id = ANY\(\$1\)`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectExec(`DELETE FROM availability_turns WHERE conversation_id = ANY\(\$1\)`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`DELETE FROM availability_conversations WHERE id = ANY\(\$1\)`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	deleted, err := repo.DeleteExpiredConversations(context.Background(), cutoff, 100)
	require.NoError(t, err)
	require.Equal(t, int64(2), deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}
