package repository

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAvailabilityUsagePersistsAndLoadsNullableTokenData(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := NewAvailabilityV2Repository(db)
	ctx := context.Background()
	usage := &service.TestUsage{PromptTokens: 1200, CompletionTokens: 200, TotalTokens: 1400, CachedTokens: 900, CacheCreationTokens: 25, ReasoningTokens: 80, UsageSource: "upstream"}
	raw, err := json.Marshal(usage)
	require.NoError(t, err)
	for _, want := range []*service.TestUsage{usage, nil} {
		var payload any
		if want != nil {
			payload = string(raw)
		}
		mock.ExpectExec(`UPDATE availability_turns SET .*token_usage = \$10::jsonb, output_images = \$11::jsonb.*WHERE owner_user_id = \$1 AND conversation_id = \$2 AND id = \$3 AND status = 'running'`).
			WithArgs(7, 12, 42, "succeeded", "reply", "", nil, nil, nil, payload, nil).
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, repo.FinalizeTurn(ctx, 7, 12, 42, service.AvailabilityV2TurnUpdate{Status: "succeeded", Content: "reply", Usage: want}))
		mock.ExpectQuery(`SELECT t.id, .*t.token_usage, t.output_images FROM availability_turns t .*WHERE t.owner_user_id = \$1 AND t.conversation_id = \$2 AND t.id = \$3`).
			WithArgs(7, 12, 42).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "conversation_id", "prompt", "content", "status", "created_at",
				"completed_at", "first_response_ms", "total_ms", "error_message", "input_image_digest", "token_usage", "output_images",
			}).AddRow(42, 12, "hello", "reply", "succeeded", time.Now(), nil, nil, nil, "", "", payload, nil))
		mock.ExpectQuery(`FROM availability_attempts WHERE owner_user_id`).WithArgs(7, 12, 42).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		turn, err := repo.GetTurn(ctx, 7, 12, 42)
		require.NoError(t, err)
		require.Equal(t, want, turn.Usage)
	}
	mock.ExpectQuery(`CASE WHEN a.status = 'succeeded' AND t.status = 'succeeded' THEN t.token_usage END`).
		WithArgs(7, 2, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"at", "account_id", "account_name", "model", "success", "first_response_ms", "total_ms", "usage"}).
			AddRow(time.Now(), 1, "first", "m", false, nil, 30, nil).
			AddRow(time.Now(), 2, "second", "m", true, 20, 120, raw))
	recent, err := repo.ListRecentTests(ctx, 7, 2, []int64{1, 2})
	require.NoError(t, err)
	require.Len(t, recent, 2)
	require.Nil(t, recent[0].Usage)
	require.Equal(t, usage, recent[1].Usage)
	require.NoError(t, mock.ExpectationsWereMet())
}
