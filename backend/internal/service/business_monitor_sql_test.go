package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

// This test only runs against the isolated PostgreSQL service created by CI.
func TestBusinessMonitorSQLIntegration(t *testing.T) {
	dsn := os.Getenv("BUSINESS_MONITOR_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL fixture not configured")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = db.ExecContext(ctx, `
CREATE TABLE accounts(id BIGINT PRIMARY KEY,name TEXT,credentials JSONB,extra JSONB,deleted_at TIMESTAMPTZ);
CREATE TABLE groups(id BIGINT PRIMARY KEY,name TEXT,rate_multiplier NUMERIC,deleted_at TIMESTAMPTZ);
CREATE TABLE model_test_jobs(source TEXT,status TEXT,upstream_account_id BIGINT,manual BOOLEAN,completed_at TIMESTAMPTZ);
CREATE TABLE usage_logs(account_id BIGINT,actual_cost NUMERIC,billing_type INT,account_stats_cost NUMERIC,total_cost NUMERIC,account_rate_multiplier NUMERIC,created_at TIMESTAMPTZ);
ALTER TABLE usage_logs ADD COLUMN image_count INT DEFAULT 0, ADD COLUMN video_count INT DEFAULT 0, ADD COLUMN image_output_tokens INT DEFAULT 0, ADD COLUMN billing_mode TEXT, ADD COLUMN inbound_endpoint TEXT;
INSERT INTO groups(id,name,rate_multiplier) VALUES(1,'test group',0.2);
INSERT INTO accounts(id,name,credentials,extra) VALUES(1,'test supplier','{"base_url":"https://Supplier.Example.Test/"}','{}');`)
	if err != nil {
		t.Fatal(err)
	}
	testCostsSQL, err := os.ReadFile("../../migrations/256_business_monitor_test_costs.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(testCostsSQL)); err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO usage_logs(account_id,actual_cost,billing_type,account_stats_cost,total_cost,account_rate_multiplier,created_at) VALUES(1,2,0,10,10,1,$1)`, businessDay(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `UPDATE accounts SET extra=jsonb_build_object('upstream_billing_probe',jsonb_build_object('status','ok','fresh_until',$1::text,'data',jsonb_build_object('billing_scope','token','resolved_rate_multiplier',0.15,'peak_rate_enabled',false))) WHERE id=1`, time.Now().Add(time.Hour).Format(time.RFC3339Nano))
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		balance := 100.0
		if call > 1 {
			balance = 110.08
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"generatedAt": time.Now(),
			"accounts":    []map[string]any{{"id": "viapi", "name": "Test", "baseUrl": "https://supplier.example.test", "balance": balance, "status": "ready"}},
		})
	}))
	defer server.Close()
	t.Setenv("BUSINESS_MONITOR_OWNER_ID", "7")
	t.Setenv("BUSINESS_MONITOR_SNAPSHOT_URL", server.URL)
	s := NewBusinessMonitorService(db)
	defer s.Stop()
	report, err := s.Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary.Revenue != 2 || report.Summary.ExpectedCost == nil || *report.Summary.ExpectedCost != 1.5 || report.Summary.GrossProfit == nil || *report.Summary.GrossProfit != 0.5 {
		t.Fatalf("wrong accounting: %+v", report.Summary)
	}
	if report.Summary.BalanceCost != nil || report.Summary.ObservedProfit != nil || !report.Summary.Partial {
		t.Fatal("first sample must not manufacture an all-day balance profit")
	}
	s.mu.Lock()
	s.lastCollect = time.Now().Add(-time.Minute)
	s.mu.Unlock()
	if _, err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	var amount float64
	if err := db.QueryRowContext(ctx, `SELECT amount FROM business_monitor_credits LIMIT 1`).Scan(&amount); err != nil || amount != 10 {
		t.Fatalf("integer recharge candidate amount=%v err=%v", amount, err)
	}
	before := calls.Load()
	if _, err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != before {
		t.Fatal("repeated manual clicks must reuse the recent sample")
	}
	fail.Store(true)
	s.mu.Lock()
	s.lastCollect = time.Now().Add(-time.Minute)
	s.mu.Unlock()
	if _, err := s.Refresh(ctx); err == nil {
		t.Fatal("failed balance response was treated as success")
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM business_monitor_samples`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("failed fetch changed saved samples: count=%d err=%v", count, err)
	}
	if err := s.observeRates(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE groups SET rate_multiplier=0.25 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := s.observeRates(ctx); err != nil {
		t.Fatal(err)
	}
	var oldRate, newRate float64
	if err := db.QueryRowContext(ctx, `SELECT old_rate,new_rate FROM business_monitor_rate_changes WHERE kind='site' LIMIT 1`).Scan(&oldRate, &newRate); err != nil || oldRate != 0.2 || newRate != 0.25 {
		t.Fatalf("rate history old=%v new=%v err=%v", oldRate, newRate, err)
	}
	for _, status := range []string{"stale", "failed", "unsupported", "unknown"} {
		if _, err := db.ExecContext(ctx, `UPDATE accounts SET extra=jsonb_set(extra,'{upstream_billing_probe,status}',to_jsonb($1::text)) WHERE id=1`, status); err != nil {
			t.Fatal(err)
		}
		report, err := s.Report(ctx, "day", "")
		if err != nil {
			t.Fatal(err)
		}
		if report.Summary.Revenue != 2 || report.Summary.ExpectedCost != nil || report.Summary.GrossProfit != nil {
			t.Fatalf("status %s incorrectly fell back to logged multiplier 1: %+v", status, report.Summary)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE accounts SET extra=jsonb_set(extra,'{upstream_billing_probe,status}','"ok"'::jsonb) WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	t.Run("midnight credit adjustment and channel replacement", func(t *testing.T) {
		testBusinessMonitorPendingSettlement(t, ctx, s, db)
	})
	legacyDay := businessDay(time.Now()).AddDate(0, 0, -2)
	if _, err := db.ExecContext(ctx, `INSERT INTO usage_logs(account_id,actual_cost,billing_type,account_stats_cost,total_cost,account_rate_multiplier,created_at) VALUES(1,2,0,10,10,1,$1)`, legacyDay); err != nil {
		t.Fatal(err)
	}
	legacy := BusinessMonitorWallet{Key: "https://supplier.example.test", Revenue: 2, RequestCount: 1, ExpectedCost: businessTestFloat(10), GrossProfit: businessTestFloat(-8)}
	payload, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO business_monitor_daily(day,wallet_key,payload) VALUES($1,$2,$3)`, legacyDay.Format("2006-01-02"), legacy.Key, string(payload)); err != nil {
		t.Fatal(err)
	}
	if repaired, err := s.repairLegacyCostDay(ctx); err != nil || !repaired {
		t.Fatalf("legacy repair: %v %v", repaired, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT payload FROM business_monitor_daily WHERE day=$1 AND wallet_key=$2`, legacyDay.Format("2006-01-02"), legacy.Key).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(payload, &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Revenue != 2 || legacy.ExpectedCost == nil || *legacy.ExpectedCost != 1.5 || legacy.GrossProfit == nil || *legacy.GrossProfit != 0.5 || legacy.CostVersion != businessCostVersion {
		t.Fatalf("saved daily repair changed income or used local multiplier: %+v", legacy)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO accounts(id,name,credentials,extra) VALUES(2,'media supplier','{"base_url":"https://supplier.example.test"}','{"upstream_billing_probe":{"status":"unsupported"}}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO usage_logs(account_id,actual_cost,billing_type,total_cost,created_at,image_count,video_count,billing_mode,inbound_endpoint) VALUES
(2,4,0,20,$1,1,0,'image','/v1/images/generations'),
(2,6,0,30,$1,0,1,'token','/v1/videos/generations')`, businessDay(time.Now())); err != nil {
		t.Fatal(err)
	}
	report, err = s.Report(ctx, "day", "")
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary.Revenue != 12 || report.Summary.ExcludedMediaRevenue != 10 || report.Summary.ExcludedMediaRequests != 2 || report.Summary.ExpectedCost == nil || *report.Summary.ExpectedCost != 1.5 || report.Summary.GrossProfit == nil || *report.Summary.GrossProfit != .5 {
		t.Fatalf("unknown image/video contaminated known text profit: %+v", report.Summary)
	}
	if len(report.Wallets) != 1 || len(report.Wallets[0].AccountIDs) != 2 || report.Wallets[0].Deviation != nil || report.Wallets[0].ObservedProfit != nil {
		t.Fatalf("shared media wallet double counted channels or compared unlike balances: %+v", report.Wallets)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO usage_logs(account_id,actual_cost,billing_type,total_cost,created_at,image_count,billing_mode) VALUES(1,2,0,10,$1,1,'image')`, businessDay(time.Now())); err != nil {
		t.Fatal(err)
	}
	report, err = s.Report(ctx, "day", "")
	if err != nil || report.Summary.ExpectedCost == nil || *report.Summary.ExpectedCost != 3 || report.Summary.GrossProfit == nil || *report.Summary.GrossProfit != 1 || report.Summary.ExcludedMediaRequests != 2 {
		t.Fatalf("valid-probe media was wrongly excluded: report=%+v err=%v", report, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO usage_logs(account_id,actual_cost,billing_type,total_cost,created_at,billing_mode) VALUES(2,1,0,10,$1,'token')`, businessDay(time.Now())); err != nil {
		t.Fatal(err)
	}
	report, err = s.Report(ctx, "day", "")
	if err != nil || report.Summary.ExpectedCost != nil || report.Summary.GrossProfit != nil || report.Summary.ExcludedMediaRequests != 2 {
		t.Fatalf("unknown text usage must not be silently excluded: report=%+v err=%v", report, err)
	}
	e := report.Summary.Estimate
	if e.Cost == nil || *e.Cost != 3 || e.GrossProfit == nil || *e.GrossProfit != 1 || e.Revenue != 4 || e.UncoveredRevenue != 11 || e.UncoveredRequests != 3 {
		t.Fatalf("mixed-wallet overview lost covered usage or included unknown profit: %+v", e)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO business_monitor_test_costs VALUES ($1,1,2,1,1,0.125),($1,2,1,0,1,0.25)`, businessDay(time.Now()).Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	report, err = s.Report(ctx, "day", "")
	if err != nil {
		t.Fatal(err)
	}
	wantTests := BusinessMonitorTestCosts{Runs: 3, ManualRuns: 1, PricedRuns: 2, EstimatedCost: .375}
	if report.Summary.TestCosts != wantTests || report.Daily[0].TestCosts != wantTests || report.Wallets[0].TestCosts != wantTests ||
		report.Summary.Estimate.Cost == nil || *report.Summary.Estimate.Cost != 3.375 ||
		*report.Summary.Estimate.GrossProfit != .625 || report.Summary.Estimate.CoveredRequests != 2 ||
		report.Wallets[0].RequestCount != 5 || report.Wallets[0].Deviation != nil || report.Summary.Revenue != 15 {
		t.Fatalf("tests must affect covered cost once without customer activity: %+v", report)
	}
	t.Run("only show linked or financially active wallets", func(t *testing.T) {
		testBusinessMonitorWalletSync(t, ctx, s, db)
	})
}

func testBusinessMonitorWalletSync(t *testing.T, ctx context.Context, s *BusinessMonitorService, db *sql.DB) {
	t.Helper()
	today := businessDay(time.Now())
	old := today.AddDate(0, 0, -3)
	// Include an obsolete sample attached to a currently existing account,
	// an unlinked idle balance, and a real change without a midnight baseline.
	_, err := db.ExecContext(ctx, `INSERT INTO accounts(id,name,credentials,extra)
		VALUES(101,'old monitor','{"base_url":"https://retired.test"}','{}'),
		(102,'relay','{"base_url":"https://alt.example.test/v1"}','{}');
		INSERT INTO business_monitor_samples(wallet_key,base_url,name,balance,status,observed_at)
		SELECT url,url,label,amount,'ready',at FROM (VALUES
			('https://retired.test','old',10,now()-interval '5 days'),
			('https://standalone.test','standalone',10,now()),
			('https://new.test','new wallet',55,now()),
			('https://movement.test','movement',9,now()),
			('https://movement.test','movement',8,now())
		) x(url,label,amount,at)`)
	if err != nil {
		t.Fatal(err)
	}
	s.aliases["https://alt.example.test/v1"] = "https://new.test"
	if _, err := db.ExecContext(ctx, `INSERT INTO business_monitor_credit_overrides(wallet_key,day,amount)
		VALUES ('https://corrected.test',$1,0)`, today.Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	r, err := s.Report(ctx, "day", "")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]BusinessMonitorWallet{}
	for _, w := range r.Wallets {
		seen[w.Key] = w
	}
	if len(seen) != 4 || seen["https://supplier.example.test"].RequestCount != 5 ||
		!seen["https://movement.test"].BalanceMoved || seen["https://corrected.test"].CreditOverride == nil ||
		!slices.Equal(seen["https://new.test"].AccountIDs, []int64{102}) || r.Summary.Revenue != 15 {
		t.Fatalf("wrong live roster or amounts: %+v", r)
	}
	// Former archives contained empty rows. Suppress them on read only.
	date := old.Format("2006-01-02")
	for _, w := range []BusinessMonitorWallet{
		{Key: "retired", Partial: true, CostVersion: businessCostVersion},
		{Key: "historic", RequestCount: 1, Revenue: 7, CostVersion: businessCostVersion},
	} {
		raw, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO business_monitor_daily(day,wallet_key,payload) VALUES($1,$2,$3)`, date, w.Key, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	r, err = s.Report(ctx, "day", date)
	if err != nil || len(r.Wallets) != 1 || r.Wallets[0].Key != "historic" || r.Summary.Revenue != 7 {
		t.Fatalf("wrong archive: %+v %v", r, err)
	}
	var rows int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM business_monitor_daily WHERE day=$1", date).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("archives were changed: %d %v", rows, err)
	}
}

// Reproduce an edit immediately after midnight, before the scheduler archives
// yesterday. Reading a provisional report must not create an archive or fetch
// the balance endpoint (the mock endpoint is failing throughout this test).
func testBusinessMonitorPendingSettlement(t *testing.T, ctx context.Context, s *BusinessMonitorService, db *sql.DB) {
	t.Helper()
	day := businessDay(time.Now()).AddDate(0, 0, -1)
	date := day.Format("2006-01-02")
	key := "https://supplier.example.test"
	read := func() *BusinessMonitorReport {
		t.Helper()
		r, err := s.Report(ctx, "day", date)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := read(); r.PendingDay != "" || len(r.Daily) != 0 || r.Finalized {
		t.Fatalf("invented an empty day before coverage: %+v", r)
	}
	removed := day.Add(18 * time.Hour)
	_, err := db.ExecContext(ctx, `INSERT INTO accounts(id,name,credentials,extra,deleted_at)
		SELECT i,'retired','{"base_url":"https://supplier.example.test"}',
		jsonb_build_object('upstream_billing_probe',jsonb_build_object('status','ok','received_at',$1::text,
			'fresh_until',CASE WHEN i=3 THEN $2::text ELSE $1::text END,
			'data',jsonb_build_object('billing_scope','token','resolved_rate_multiplier',0.10,'peak_rate_enabled',false))),$3
		FROM generate_series(3,4) i`, removed.Add(-time.Minute).Format(time.RFC3339Nano), removed.Add(time.Minute).Format(time.RFC3339Nano), removed)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := s.accountCatalog(ctx, day, day.AddDate(0, 0, 1))
	if err != nil || catalog[3].ProbeRate == nil || *catalog[3].ProbeRate != .10 || catalog[4].ProbeRate != nil || catalog[4].RateStatus != "stale" {
		t.Fatalf("incorrect historical probe validity: %+v err=%v", catalog, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO usage_logs(account_id,actual_cost,billing_type,total_cost,created_at)
		VALUES(1,2,0,10,$1),(3,3,0,20,$1)`, day.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO business_monitor_samples(wallet_key,base_url,name,balance,status,observed_at)
		SELECT $1,$1,'Test',100,'ready',t FROM generate_series($2::timestamptz,$3::timestamptz,interval '10 minutes') AS t`,
		key, day, day.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	snapshot := read()
	if snapshot.PendingDay != date || snapshot.Finalized || len(snapshot.Wallets) != 1 || snapshot.Wallets[0].RequestCount != 2 || snapshot.Summary.Revenue != 5 || snapshot.Summary.ExpectedCost == nil || *snapshot.Summary.ExpectedCost != 3.5 {
		t.Fatalf("missing provisional data or wrong wallet: %+v", snapshot)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO business_monitor_test_costs VALUES ($1,3,2,1,2,0.375)`, date); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCreditOverride(ctx, key, date, businessAmount(150), " confirmed "); err != nil {
		t.Fatal(err)
	}
	check := func(r *BusinessMonitorReport, finalized bool) {
		t.Helper()
		if r.Finalized != finalized || (r.PendingDay == date) == finalized || len(r.Daily) != 1 ||
			r.Summary.Revenue != 5 || len(r.Wallets) != 1 || r.Wallets[0].Credits != 150 || r.Summary.TestCosts.Runs != 2 ||
			r.Summary.ExpectedCost == nil || *r.Summary.ExpectedCost != 3.875 || *r.Summary.GrossProfit != 1.125 ||
			r.Summary.Deviation == nil || *r.Summary.Deviation != 146.125 ||
			r.Wallets[0].CreditNote != "confirmed" || r.Summary.BalanceCost == nil || *r.Summary.BalanceCost != 150 {
			t.Fatalf("report after edit finalized=%t: %+v", finalized, r)
		}
	}
	check(read(), false)
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM business_monitor_daily WHERE day=$1`, date).Scan(&n); err != nil || n != 0 {
		t.Fatalf("reading a pending day wrote an archive: %d %v", n, err)
	}
	// Simulate a write between aggregation and the scheduler's commit.
	syncSnapshot := func(want float64) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := businessLockDay(ctx, tx, date); err != nil {
			t.Fatal(err)
		}
		if err := businessSyncDayCredits(ctx, tx, date, snapshot.Wallets); err != nil || snapshot.Wallets[0].Credits != want {
			t.Fatalf("stale day-end snapshot: %+v err=%v", snapshot.Wallets, err)
		}
	}
	syncSnapshot(150)
	if err := s.saveDay(ctx, day); err != nil {
		t.Fatal(err)
	}
	check(read(), true)
	if err := s.SetCreditOverride(ctx, key, date, nil, "ignored"); err != nil {
		t.Fatal(err)
	}
	syncSnapshot(0)
	if r := read(); r.Summary.Revenue != 5 || !r.Finalized || r.Wallets[0].CreditOverride != nil || r.Wallets[0].CreditNote != "" || r.Wallets[0].Credits != 0 ||
		r.Summary.TestCosts.EstimatedCost != .375 || *r.Summary.Estimate.Cost != 3.875 || *r.Summary.Deviation != -3.875 {
		t.Fatalf("clearing a saved adjustment changed the wrong values: %+v", r)
	}
}
