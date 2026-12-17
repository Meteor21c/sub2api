//go:build unit

package repository

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestModelTestCostSQL(t *testing.T) {
	dsn := os.Getenv("BUSINESS_MONITOR_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL fixture not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	// Force every statement onto this connection's private temporary schema.
	db.SetMaxOpenConns(1)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	exec(`SET search_path=pg_temp;
		CREATE TEMP TABLE users(id BIGINT PRIMARY KEY);
		CREATE TEMP TABLE groups(id BIGINT PRIMARY KEY);
		CREATE TEMP TABLE api_keys(id BIGINT PRIMARY KEY);
		INSERT INTO users VALUES (1);`)
	migrate := func(name string) {
		t.Helper()
		script, err := os.ReadFile("../../migrations/" + name + ".sql")
		require.NoError(t, err)
		exec(string(script))
	}
	migrate("252_model_tests")
	migrate("253_model_test_admin")
	migrate("254_model_test_plan_interval")
	worker := uuid.NewString()
	insert := func(source string, manual bool) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO model_test_jobs(id,worker_id,status,source,manual,owner_user_id,group_id,label,model,test_kind)
			VALUES ($1,$2,'running',$3::varchar,$4,CASE WHEN $3::varchar='user' THEN 1 END,1,'fixture','model','candy')`,
			id, worker, source, manual)
		return id
	}
	// Bootstrap only today's successful internal probes. Those old records
	// lack the cache split, so the migration cannot label them as priced.
	exec(`UPDATE model_test_jobs SET upstream_account_id=70,status='succeeded',completed_at=NOW() WHERE id=$1`, insert("scheduled", true))
	exec(`UPDATE model_test_jobs SET upstream_account_id=70,status='succeeded',completed_at=NOW()-INTERVAL '1 day' WHERE id=$1`, insert("scheduled", true))
	exec(`UPDATE model_test_jobs SET upstream_account_id=70,status='succeeded',completed_at=NOW() WHERE id=$1`, insert("user", false))
	migrate("256_business_monitor_test_costs")
	migrate("256_business_monitor_test_costs")
	check := func(runs, manual, priced int, cost float64) {
		t.Helper()
		var n, m, p, dates int
		var amount float64
		err := db.QueryRowContext(ctx, `SELECT count(*),sum(runs),sum(manual_runs),sum(priced_runs),sum(estimated_cost)
			FROM business_monitor_test_costs`).Scan(&dates, &n, &m, &p, &amount)
		require.NoError(t, err)
		require.Equal(t, []int{1, runs, manual, priced}, []int{dates, n, m, p})
		require.InDelta(t, cost, amount, 1e-12)
	}
	check(1, 1, 0, 0)
	repo := NewModelTestRepository(db)
	id := int64(70)
	cost := 0.000123456789
	job := &service.ModelTestJob{ID: insert("scheduled", false), Status: "succeeded", Verdict: "correct", UpstreamAccountID: &id, UpstreamTestCost: &cost}
	require.NoError(t, repo.Finish(ctx, uuid.NewString(), job))
	check(1, 1, 0, 0)
	require.NoError(t, repo.Finish(ctx, worker, job))
	require.NoError(t, repo.Finish(ctx, worker, job))
	check(2, 1, 1, cost)
	job.ID = insert("user", false)
	require.NoError(t, repo.Finish(ctx, worker, job))
	job.ID, job.Status = insert("scheduled", false), "failed"
	require.NoError(t, repo.Finish(ctx, worker, job))
	job.ID, job.Status = insert("scheduled", true), "succeeded"
	exec(`UPDATE model_test_jobs SET deleted_at=NOW() WHERE id=$1`, job.ID)
	require.NoError(t, repo.Finish(ctx, worker, job))
	job.ID = insert("scheduled", false)
	exec(`UPDATE model_test_jobs SET expires_at=NOW()-INTERVAL '1 second' WHERE id=$1`, job.ID)
	require.NoError(t, repo.Finish(ctx, worker, job))
	check(2, 1, 1, cost)
	job.ID, job.UpstreamTestCost = insert("scheduled", true), nil
	require.NoError(t, repo.Finish(ctx, worker, job))
	check(3, 2, 1, cost)
	job.ID, job.UpstreamTestCost = insert("scheduled", true), new(float64)
	require.NoError(t, repo.Finish(ctx, worker, job))
	check(4, 3, 2, cost)
	var userStatus string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT status FROM model_test_jobs WHERE source='user' AND worker_id=$1 AND completed_at IS NOT NULL AND verdict='correct'`, worker).Scan(&userStatus))
	require.Equal(t, "succeeded", userStatus)
	t.Run("worker and scheduler tick together", func(t *testing.T) {
		testDueProbeDuringClaim(t, ctx, db, dsn)
	})
}

func testDueProbeDuringClaim(t *testing.T, ctx context.Context, db *sql.DB, dsn string) {
	t.Helper()
	_, err := db.ExecContext(ctx, `INSERT INTO groups VALUES (1);
		INSERT INTO model_test_plans(label,group_id,model,test_kind,enabled,next_run_at,interval_minutes)
		VALUES ('time-test',1,'model','candy',TRUE,NOW()-INTERVAL '1 minute',180)`)
	require.NoError(t, err)
	var schedulerPID int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&schedulerPID))
	// A claim holds exactly this lock while it checks available capacity.
	claims, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer func() { _ = claims.Close() }()
	claim, err := claims.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = claim.Rollback() }()
	_, err = claim.ExecContext(ctx, "SELECT pg_advisory_xact_lock(725201)")
	require.NoError(t, err)
	repo := NewModelTestRepository(db)
	done := make(chan error, 1)
	go func() { done <- repo.EnqueueDue(ctx) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := claim.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks
			WHERE pid=$1 AND locktype='advisory' AND objid=725201 AND NOT granted)`, schedulerPID).Scan(&waiting)
		return err == nil && waiting
	}, time.Second, 10*time.Millisecond, "scheduler skipped a due tick because a worker was claiming")
	require.NoError(t, claim.Commit())
	require.NoError(t, <-done)
	require.NoError(t, repo.EnqueueDue(ctx))
	var n, minutes int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*),MAX(EXTRACT(EPOCH FROM (p.next_run_at-p.last_run_at))/60)::int
		FROM model_test_jobs j JOIN model_test_plans p ON p.id=j.plan_id WHERE j.status='queued' AND j.source='scheduled'`).Scan(&n, &minutes))
	require.Equal(t, 1, n)
	require.Equal(t, 180, minutes)
}
