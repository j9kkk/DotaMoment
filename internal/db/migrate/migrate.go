// Package migrate provides the unified, clean-slate SQLite schema migrator
// shared by every domain store backed by data/jobs.db (D-12).
//
// Design invariants:
//   - Single source of truth for all tables & indexes sharing jobs.db.
//   - Zero legacy ALTER TABLE column-patching blocks.
//   - Strict idempotency tracked in schema_migrations(version, name, applied_at).
package migrate

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Migration defines a single forward-only versioned DDL step.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// CurrentVersion is the latest schema version applied by Apply.
const CurrentVersion = 1

var migrations = []Migration{
	{
		Version: 1,
		Name:    "v1_clean_slate_schema",
		SQL:     v1SchemaSQL,
	},
}

// Apply idempotently runs all unapplied migrations on db inside transactions.
func Apply(db *sql.DB) error {
	if db == nil {
		return errors.New("db/migrate: nil *sql.DB")
	}
	const metaDDL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at INTEGER NOT NULL
);`
	if _, err := db.Exec(metaDDL); err != nil {
		return fmt.Errorf("db/migrate: init schema_migrations: %w", err)
	}

	for _, m := range migrations {
		var exists int
		err := db.QueryRow(`SELECT 1 FROM schema_migrations WHERE version = ?`, m.Version).Scan(&exists)
		if err == nil && exists == 1 {
			continue
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("db/migrate: check version %d (%s): %w", m.Version, m.Name, err)
		}

		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("db/migrate: begin tx for v%d (%s): %w", m.Version, m.Name, err)
		}
		if _, err := tx.Exec(m.SQL); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("db/migrate: apply v%d (%s): %w", m.Version, m.Name, err)
		}
		if _, err := tx.Exec(
			`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.Version, m.Name, time.Now().UTC().Unix(),
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("db/migrate: record v%d (%s): %w", m.Version, m.Name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("db/migrate: commit v%d (%s): %w", m.Version, m.Name, err)
		}
	}
	return nil
}

// Version returns the highest applied migration version (0 if none).
func Version(db *sql.DB) (int, error) {
	if db == nil {
		return 0, errors.New("db/migrate: nil *sql.DB")
	}
	var v sql.NullInt64
	err := db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	if err != nil {
		return 0, err
	}
	if !v.Valid {
		return 0, nil
	}
	return int(v.Int64), nil
}

const v1SchemaSQL = `
-- ============================================================================
-- 1. Core Jobs, Analyses, Match Previews, Master Tapes & Showcase
-- ============================================================================
CREATE TABLE IF NOT EXISTS jobs (
	id TEXT PRIMARY KEY,
	batch_id TEXT NOT NULL DEFAULT '',
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	template_id TEXT NOT NULL DEFAULT '',
	template_hash TEXT NOT NULL DEFAULT '',
	priority INTEGER NOT NULL DEFAULT 0,
	options_json TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	stage TEXT NOT NULL DEFAULT '',
	stage_detail TEXT NOT NULL DEFAULT '',
	progress INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	highlights TEXT NOT NULL DEFAULT '',
	analysis_id TEXT NOT NULL DEFAULT '',
	analyzer_version TEXT NOT NULL DEFAULT '',
	replay_path TEXT NOT NULL DEFAULT '',
	retry_count INTEGER NOT NULL DEFAULT 0,
	worker_id TEXT NOT NULL DEFAULT '',
	lease_token TEXT NOT NULL DEFAULT '',
	lease_expires_at INTEGER NOT NULL DEFAULT 0,
	client_ip TEXT NOT NULL DEFAULT '',
	video_key TEXT NOT NULL DEFAULT '',
	poster_key TEXT NOT NULL DEFAULT '',
	cover_key TEXT NOT NULL DEFAULT '',
	user_id TEXT NOT NULL DEFAULT '',
	cost_credits INTEGER NOT NULL DEFAULT 0,
	billing_state TEXT NOT NULL DEFAULT 'none',
	reuse_quoted INTEGER NOT NULL DEFAULT 0,
	share_token TEXT NOT NULL DEFAULT '',
	media_expired_at INTEGER NOT NULL DEFAULT 0,
	master_reused INTEGER NOT NULL DEFAULT 0,
	needs_record INTEGER NOT NULL DEFAULT 0,
	is_public INTEGER NOT NULL DEFAULT 0,
	is_featured INTEGER NOT NULL DEFAULT 0,
	view_count INTEGER NOT NULL DEFAULT 0,
	like_count INTEGER NOT NULL DEFAULT 0,
	ready_at INTEGER NOT NULL DEFAULT 0,
	render_started_at INTEGER NOT NULL DEFAULT 0,
	finished_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_jobs_status ON jobs(status);
CREATE INDEX IF NOT EXISTS idx_jobs_created ON jobs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_queue ON jobs(status, priority DESC, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_jobs_client_ip ON jobs(client_ip, status);
CREATE INDEX IF NOT EXISTS idx_jobs_user_created ON jobs(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_billing_frozen ON jobs(billing_state) WHERE billing_state = 'frozen';
CREATE INDEX IF NOT EXISTS idx_jobs_share_token ON jobs(share_token) WHERE share_token != '';
CREATE INDEX IF NOT EXISTS idx_jobs_batch_id ON jobs(batch_id) WHERE batch_id != '';
CREATE INDEX IF NOT EXISTS idx_jobs_public_showcase ON jobs(is_public, is_featured DESC, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_analysis_id ON jobs(analysis_id) WHERE analysis_id != '';

CREATE TABLE IF NOT EXISTS analyses (
	id TEXT PRIMARY KEY,
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	source TEXT NOT NULL DEFAULT 'preview',
	analyzer_version TEXT NOT NULL DEFAULT '',
	clips_signature TEXT NOT NULL DEFAULT '',
	highlights_json TEXT NOT NULL,
	match_duration_sec REAL NOT NULL DEFAULT 0,
	replay_path TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_analyses_match_player ON analyses(match_id, steam32_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_analyses_signature ON analyses(match_id, steam32_id, clips_signature);
CREATE INDEX IF NOT EXISTS idx_analyses_exp ON analyses(expires_at) WHERE expires_at > 0;

CREATE TABLE IF NOT EXISTS match_previews (
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	source TEXT NOT NULL DEFAULT 'preview',
	analyzer_version TEXT NOT NULL DEFAULT '',
	analysis_id TEXT NOT NULL DEFAULT '',
	match_duration_sec REAL NOT NULL DEFAULT 0,
	highlights_json TEXT NOT NULL,
	replay_path TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	PRIMARY KEY (match_id, steam32_id)
);
CREATE INDEX IF NOT EXISTS idx_match_previews_exp ON match_previews(expires_at);

CREATE TABLE IF NOT EXISTS master_tapes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	tape_key TEXT NOT NULL,
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	storage_backend TEXT NOT NULL DEFAULT 'local',
	node_id TEXT NOT NULL DEFAULT 'local',
	local_dir TEXT NOT NULL DEFAULT '',
	hud_mode TEXT NOT NULL,
	size TEXT NOT NULL,
	fps INTEGER NOT NULL,
	recorder_profile_hash TEXT NOT NULL,
	clips_hash TEXT NOT NULL,
	storage_prefix TEXT NOT NULL DEFAULT '',
	manifest_json TEXT NOT NULL,
	highlights_snapshot_json TEXT NOT NULL DEFAULT '',
	analysis_id TEXT NOT NULL DEFAULT '',
	analyzer_version TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'active',
	total_bytes INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	UNIQUE(match_id, steam32_id, clips_hash, recorder_profile_hash, storage_backend, node_id)
);
CREATE INDEX IF NOT EXISTS idx_master_tapes_match_status ON master_tapes(match_id, steam32_id, status, expires_at DESC);
CREATE INDEX IF NOT EXISTS idx_master_tapes_tape_key ON master_tapes(tape_key, status);
CREATE INDEX IF NOT EXISTS idx_master_tapes_exp ON master_tapes(expires_at);

CREATE TABLE IF NOT EXISTS job_likes (
	job_id TEXT NOT NULL,
	actor_key TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (job_id, actor_key)
);
CREATE INDEX IF NOT EXISTS idx_job_likes_actor ON job_likes(actor_key);

CREATE TABLE IF NOT EXISTS job_views (
	job_id TEXT NOT NULL,
	actor_key TEXT NOT NULL,
	bucket_hour INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (job_id, actor_key, bucket_hour)
);
CREATE INDEX IF NOT EXISTS idx_job_views_job ON job_views(job_id);

-- ============================================================================
-- 2. Auth, Sessions, Guest Quota, Verification Codes & Audit Logs
-- ============================================================================
CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	email TEXT NOT NULL DEFAULT '',
	email_verified INTEGER NOT NULL DEFAULT 0,
	password_hash TEXT NOT NULL DEFAULT '',
	phone TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT 'user',
	nickname TEXT NOT NULL DEFAULT '',
	avatar_url TEXT NOT NULL DEFAULT '',
	wechat_unionid TEXT NOT NULL DEFAULT '',
	wechat_web_openid TEXT NOT NULL DEFAULT '',
	wechat_mp_openid TEXT NOT NULL DEFAULT '',
	steam32_id INTEGER NOT NULL DEFAULT 0,
	referral_code TEXT NOT NULL UNIQUE,
	referred_by TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'active',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_unionid
	ON users(wechat_unionid) WHERE wechat_unionid != '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_web_openid
	ON users(wechat_web_openid) WHERE wechat_web_openid != '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_mp_openid
	ON users(wechat_mp_openid) WHERE wechat_mp_openid != '';
CREATE INDEX IF NOT EXISTS idx_users_steam32
	ON users(steam32_id) WHERE steam32_id > 0;
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email
	ON users(email) WHERE email != '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_phone
	ON users(phone) WHERE phone != '';

CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	client_type TEXT NOT NULL DEFAULT 'web',
	user_agent TEXT NOT NULL DEFAULT '',
	client_ip TEXT NOT NULL DEFAULT '',
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	last_seen_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_exp ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS guest_daily_usage (
	guest_key TEXT NOT NULL,
	day TEXT NOT NULL,
	used_count INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (guest_key, day)
);
CREATE INDEX IF NOT EXISTS idx_guest_daily_day ON guest_daily_usage(day);

CREATE TABLE IF NOT EXISTS email_verification_codes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL,
	purpose TEXT NOT NULL,
	code_hash TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	used_at INTEGER NOT NULL DEFAULT 0,
	client_ip TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_evc_email_purpose_created
	ON email_verification_codes(email, purpose, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_evc_ip_created
	ON email_verification_codes(client_ip, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_evc_expires
	ON email_verification_codes(expires_at);

CREATE TABLE IF NOT EXISTS auth_audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	actor_id TEXT NOT NULL DEFAULT '',
	target_user_id TEXT NOT NULL DEFAULT '',
	action TEXT NOT NULL,
	result TEXT NOT NULL DEFAULT '',
	client_ip TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_auth_audit_created
	ON auth_audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_auth_audit_target
	ON auth_audit_logs(target_user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_auth_audit_action
	ON auth_audit_logs(action, created_at DESC);

-- ============================================================================
-- 3. Billing, Credits, Subscriptions, Referrals & Promo Codes
-- ============================================================================
CREATE TABLE IF NOT EXISTS credit_accounts (
	user_id TEXT PRIMARY KEY,
	balance INTEGER NOT NULL DEFAULT 0 CHECK (balance >= 0),
	frozen  INTEGER NOT NULL DEFAULT 0 CHECK (frozen >= 0),
	total_earned INTEGER NOT NULL DEFAULT 0,
	total_spent  INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS credit_ledger (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	delta_balance INTEGER NOT NULL,
	delta_frozen  INTEGER NOT NULL,
	balance_after INTEGER NOT NULL,
	frozen_after  INTEGER NOT NULL,
	ref_type TEXT NOT NULL DEFAULT '',
	ref_id   TEXT NOT NULL DEFAULT '',
	idempotency_key TEXT NOT NULL UNIQUE,
	note TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ledger_user_created ON credit_ledger(user_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_ledger_ref ON credit_ledger(ref_type, ref_id);

CREATE TABLE IF NOT EXISTS subscriptions (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	plan_code TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active',
	started_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	monthly_quota INTEGER NOT NULL DEFAULT 60,
	used_quota INTEGER NOT NULL DEFAULT 0,
	quota_reset_at INTEGER NOT NULL,
	source_order_no TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_subs_user_exp ON subscriptions(user_id, expires_at DESC);

CREATE TABLE IF NOT EXISTS referrals (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	inviter_user_id TEXT NOT NULL,
	invitee_user_id TEXT NOT NULL UNIQUE,
	status TEXT NOT NULL DEFAULT 'bound',
	inviter_credits INTEGER NOT NULL DEFAULT 0,
	invitee_credits INTEGER NOT NULL DEFAULT 0,
	trigger_job_id TEXT NOT NULL DEFAULT '',
	rewarded_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_referrals_inviter ON referrals(inviter_user_id);

CREATE TABLE IF NOT EXISTS referral_milestones (
	inviter_user_id TEXT NOT NULL,
	milestone_key TEXT NOT NULL,
	reward_kind TEXT NOT NULL,
	reward_value INTEGER NOT NULL DEFAULT 0,
	granted_at INTEGER NOT NULL,
	PRIMARY KEY (inviter_user_id, milestone_key)
);

CREATE TABLE IF NOT EXISTS promo_codes (
	id TEXT PRIMARY KEY,
	code TEXT NOT NULL UNIQUE,
	reward_kind TEXT NOT NULL,
	credits_amount INTEGER NOT NULL DEFAULT 0,
	trial_days INTEGER NOT NULL DEFAULT 0,
	trial_quota INTEGER NOT NULL DEFAULT 0,
	max_uses INTEGER NOT NULL DEFAULT 1,
	used_count INTEGER NOT NULL DEFAULT 0,
	per_user_limit INTEGER NOT NULL DEFAULT 1,
	campaign TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'active',
	expires_at INTEGER NOT NULL DEFAULT 0,
	note TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_promo_codes_created ON promo_codes(created_at DESC);

CREATE TABLE IF NOT EXISTS promo_redemptions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	promo_id TEXT NOT NULL,
	code TEXT NOT NULL,
	user_id TEXT NOT NULL,
	reward_kind TEXT NOT NULL,
	credits_granted INTEGER NOT NULL DEFAULT 0,
	trial_days INTEGER NOT NULL DEFAULT 0,
	trial_quota INTEGER NOT NULL DEFAULT 0,
	redeemed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_promo_redemptions_promo_user ON promo_redemptions(promo_id, user_id);
CREATE INDEX IF NOT EXISTS idx_promo_redemptions_user ON promo_redemptions(user_id, redeemed_at DESC);

-- ============================================================================
-- 4. Payment Orders
-- ============================================================================
CREATE TABLE IF NOT EXISTS orders (
	order_no TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	sku TEXT NOT NULL,
	title TEXT NOT NULL,
	amount_fen INTEGER NOT NULL,
	currency TEXT NOT NULL DEFAULT 'CNY',
	channel TEXT NOT NULL DEFAULT 'native',
	provider TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	pay_url TEXT NOT NULL DEFAULT '',
	prepay_params_json TEXT NOT NULL DEFAULT '',
	provider_trade_no TEXT NOT NULL DEFAULT '',
	raw_notify TEXT NOT NULL DEFAULT '',
	paid_at INTEGER NOT NULL DEFAULT 0,
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_orders_user_created ON orders(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_orders_status_exp ON orders(status, expires_at);

-- ============================================================================
-- 5. Notify Subscriptions
-- ============================================================================
CREATE TABLE IF NOT EXISTS job_subscriptions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	job_id TEXT NOT NULL,
	user_id TEXT NOT NULL,
	mp_openid TEXT NOT NULL,
	template_id TEXT NOT NULL,
	page_path TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	error TEXT NOT NULL DEFAULT '',
	sent_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_job_subs_unique
	ON job_subscriptions(job_id, user_id, template_id);
CREATE INDEX IF NOT EXISTS idx_job_subs_job_status
	ON job_subscriptions(job_id, status);

-- ============================================================================
-- 6. Analytics Events
-- ============================================================================
CREATE TABLE IF NOT EXISTS analytics_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	event_name TEXT NOT NULL,
	user_id TEXT NOT NULL DEFAULT '',
	session_key TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL DEFAULT 'web',
	template_id TEXT NOT NULL DEFAULT '',
	job_id TEXT NOT NULL DEFAULT '',
	meta_json TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_analytics_event_created
	ON analytics_events(event_name, created_at);
CREATE INDEX IF NOT EXISTS idx_analytics_tpl_created
	ON analytics_events(template_id, created_at);
CREATE INDEX IF NOT EXISTS idx_analytics_created
	ON analytics_events(created_at);

-- ============================================================================
-- 7. Creator Presets
-- ============================================================================
CREATE TABLE IF NOT EXISTS creator_presets (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	name TEXT NOT NULL,
	template_ids_json TEXT NOT NULL,
	quality TEXT NOT NULL DEFAULT 'social',
	bgm TEXT NOT NULL DEFAULT '',
	watermark INTEGER,
	show_callout INTEGER,
	custom_tag TEXT NOT NULL DEFAULT '',
	is_default INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_creator_presets_user
	ON creator_presets(user_id, is_default DESC, updated_at DESC);

-- ============================================================================
-- 8. Post-Match Watcher
-- ============================================================================
CREATE TABLE IF NOT EXISTS match_watches (
	user_id TEXT PRIMARY KEY,
	steam32_id INTEGER NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	min_kills INTEGER NOT NULL DEFAULT 10,
	notify_wechat INTEGER NOT NULL DEFAULT 0,
	auto_render INTEGER NOT NULL DEFAULT 0,
	auto_render_daily_limit INTEGER NOT NULL DEFAULT 2,
	email_notify INTEGER NOT NULL DEFAULT 0,
	last_seen_match_id INTEGER NOT NULL DEFAULT 0,
	last_checked_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_match_watches_enabled
	ON match_watches(enabled, last_checked_at ASC);

CREATE TABLE IF NOT EXISTS watch_alerts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL,
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	hero_cn TEXT NOT NULL DEFAULT '',
	kills INTEGER NOT NULL DEFAULT 0,
	deaths INTEGER NOT NULL DEFAULT 0,
	assists INTEGER NOT NULL DEFAULT 0,
	win INTEGER NOT NULL DEFAULT 0,
	reason TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'unread',
	auto_job_id TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_watch_alerts_user_match
	ON watch_alerts(user_id, match_id);
CREATE INDEX IF NOT EXISTS idx_watch_alerts_user_status
	ON watch_alerts(user_id, status, created_at DESC);
`
