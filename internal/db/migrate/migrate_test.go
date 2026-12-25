package migrate

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestApplyIdempotentAndCleanV1Schema(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "jobs.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	// 1. Apply twice to verify strict idempotency.
	if err := Apply(db); err != nil {
		t.Fatalf("first Apply failed: %v", err)
	}
	if err := Apply(db); err != nil {
		t.Fatalf("second Apply failed: %v", err)
	}
	ver, err := Version(db)
	if err != nil || ver != CurrentVersion {
		t.Fatalf("Version() = (%d, %v), want (%d, nil)", ver, err, CurrentVersion)
	}

	// 2. Verify zero ALTER TABLE statements exist in v1 DDL.
	if strings.Contains(strings.ToUpper(v1SchemaSQL), "ALTER TABLE") {
		t.Fatal("v1SchemaSQL must not contain any ALTER TABLE statements")
	}

	// 3. Verify all 21 domain tables + schema_migrations exist.
	wantTables := []string{
		"schema_migrations",
		"jobs", "analyses", "match_previews", "master_tapes", "job_likes", "job_views",
		"users", "sessions", "guest_daily_usage", "email_verification_codes", "auth_audit_logs",
		"credit_accounts", "credit_ledger", "subscriptions", "referrals", "referral_milestones",
		"promo_codes", "promo_redemptions",
		"orders",
		"job_subscriptions",
		"analytics_events",
		"creator_presets",
		"match_watches", "watch_alerts",
	}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatalf("query tables: %v", err)
	}
	gotTables := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		gotTables[name] = true
	}
	rows.Close()

	for _, tbl := range wantTables {
		if !gotTables[tbl] {
			t.Errorf("missing expected table %q", tbl)
		}
	}

	// 4. Verify jobs.template_id has empty default (no hardcoded cinema-combat-16x9) and media_expired_at is INTEGER.
	tRows, err := db.Query(`PRAGMA table_info(jobs)`)
	if err != nil {
		t.Fatalf("table_info(jobs): %v", err)
	}
	defer tRows.Close()
	cols := make(map[string]struct {
		ctype string
		dflt  string
	})
	for tRows.Next() {
		var cid, notNull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := tRows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		cols[name] = struct {
			ctype string
			dflt  string
		}{ctype: strings.ToUpper(ctype), dflt: dflt.String}
	}
	if cols["template_id"].dflt != "''" {
		t.Fatalf("jobs.template_id default = %q, want empty string literal ''", cols["template_id"].dflt)
	}
	if cols["media_expired_at"].ctype != "INTEGER" {
		t.Fatalf("jobs.media_expired_at type = %q, want INTEGER", cols["media_expired_at"].ctype)
	}
	for _, col := range []string{"analysis_id", "analyzer_version", "template_hash", "reuse_quoted", "lease_token", "lease_expires_at"} {
		if _, ok := cols[col]; !ok {
			t.Errorf("jobs table missing v2 column %q", col)
		}
	}
}
