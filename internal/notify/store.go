package notify

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const maxSubscriptionErrorRunes = 256

// JobSubscription 表示一条任务订阅消息记录（对齐 docs/phase3-spec.md §2.1.3）。
type JobSubscription struct {
	ID         int64     `json:"subscription_id"`
	JobID      string    `json:"job_id"`
	UserID     string    `json:"user_id"`
	MPOpenID   string    `json:"-"`
	TemplateID string    `json:"template_id"`
	PagePath   string    `json:"page_path,omitempty"`
	Status     string    `json:"status"`
	Error      string    `json:"error,omitempty"`
	SentAt     time.Time `json:"sent_at,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// Store 负责 job_subscriptions 表的 SQLite 持久化（共享 data/jobs.db 连接）。
type Store struct {
	db      *sql.DB
	nowFunc func() time.Time
}

// NewStore 在共享 SQLite 数据库上初始化 job_subscriptions 表并返回 Store。
func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("notify: store requires non-nil *sql.DB")
	}
	s := &Store{
		db:      db,
		nowFunc: time.Now,
	}
	if err := s.Migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

// Migrate 幂等创建 job_subscriptions 表与索引（对齐 docs/phase3-spec.md §2.1.2）。
func (s *Store) Migrate() error {
	const schema = `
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
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("notify: migrate job_subscriptions failed: %w", err)
	}
	return nil
}

func (s *Store) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

// UpsertPending 幂等登记或更新待推送订阅记录；若该 (job_id, user_id, template_id) 已为 sent 状态则保持不变。
func (s *Store) UpsertPending(sub JobSubscription) (*JobSubscription, error) {
	jobID := strings.TrimSpace(sub.JobID)
	userID := strings.TrimSpace(sub.UserID)
	mpOpenID := strings.TrimSpace(sub.MPOpenID)
	templateID := strings.TrimSpace(sub.TemplateID)
	pagePath := strings.TrimSpace(sub.PagePath)
	if jobID == "" || userID == "" || mpOpenID == "" || templateID == "" {
		return nil, errors.New("notify: job_id, user_id, mp_openid, and template_id are required")
	}

	createdAt := sub.CreatedAt
	if createdAt.IsZero() {
		createdAt = s.now().UTC()
	}

	_, err := s.db.Exec(`
INSERT INTO job_subscriptions (
	job_id, user_id, mp_openid, template_id, page_path, status, error, sent_at, created_at
) VALUES (?, ?, ?, ?, ?, ?, '', 0, ?)
ON CONFLICT(job_id, user_id, template_id) DO UPDATE SET
	mp_openid = CASE WHEN job_subscriptions.status = 'sent' THEN job_subscriptions.mp_openid ELSE excluded.mp_openid END,
	page_path = CASE WHEN job_subscriptions.status = 'sent' THEN job_subscriptions.page_path ELSE excluded.page_path END,
	status    = CASE WHEN job_subscriptions.status = 'sent' THEN job_subscriptions.status ELSE excluded.status END,
	error     = CASE WHEN job_subscriptions.status = 'sent' THEN job_subscriptions.error ELSE '' END
`, jobID, userID, mpOpenID, templateID, pagePath, SubStatusPending, createdAt.UTC().Unix())
	if err != nil {
		return nil, fmt.Errorf("notify: upsert subscription failed: %w", err)
	}

	return s.GetByKey(jobID, userID, templateID)
}

// GetByKey 按唯一键 (job_id, user_id, template_id) 查询单条订阅记录。
func (s *Store) GetByKey(jobID, userID, templateID string) (*JobSubscription, error) {
	row := s.db.QueryRow(`
SELECT id, job_id, user_id, mp_openid, template_id, page_path, status, error, sent_at, created_at
FROM job_subscriptions
WHERE job_id = ? AND user_id = ? AND template_id = ?
`, jobID, userID, templateID)
	return scanSubscription(row)
}

// ListPendingByJob 查询指定任务全部待发送（pending）的订阅记录，读取完毕立即关闭 rows。
func (s *Store) ListPendingByJob(jobID string) ([]*JobSubscription, error) {
	return s.listByJob(jobID, true)
}

// ListByJob 查询指定任务的全部订阅记录（按 id 升序）。
func (s *Store) ListByJob(jobID string) ([]*JobSubscription, error) {
	return s.listByJob(jobID, false)
}

func (s *Store) listByJob(jobID string, pendingOnly bool) ([]*JobSubscription, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if pendingOnly {
		rows, err = s.db.Query(`
SELECT id, job_id, user_id, mp_openid, template_id, page_path, status, error, sent_at, created_at
FROM job_subscriptions
WHERE job_id = ? AND status = ?
ORDER BY id ASC
`, jobID, SubStatusPending)
	} else {
		rows, err = s.db.Query(`
SELECT id, job_id, user_id, mp_openid, template_id, page_path, status, error, sent_at, created_at
FROM job_subscriptions
WHERE job_id = ?
ORDER BY id ASC
`, jobID)
	}
	if err != nil {
		return nil, fmt.Errorf("notify: list subscriptions failed: %w", err)
	}
	defer rows.Close()

	subs := make([]*JobSubscription, 0)
	for rows.Next() {
		sub, serr := scanSubscription(rows)
		if serr != nil {
			return nil, serr
		}
		subs = append(subs, sub)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("notify: iterate subscriptions failed: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("notify: close subscriptions rows failed: %w", err)
	}
	return subs, nil
}

// MarkSent 将指定订阅记录标记为已发送（sent）。
func (s *Store) MarkSent(id int64, sentAt time.Time) error {
	if sentAt.IsZero() {
		sentAt = s.now().UTC()
	}
	_, err := s.db.Exec(
		`UPDATE job_subscriptions SET status = ?, error = '', sent_at = ? WHERE id = ?`,
		SubStatusSent, sentAt.UTC().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("notify: mark subscription %d sent failed: %w", id, err)
	}
	return nil
}

// MarkFailed 将指定订阅记录标记为失败（failed），并将错误信息安全截断至 256 字符以内。
func (s *Store) MarkFailed(id int64, errMsg string) error {
	errMsg = truncateRunes(strings.TrimSpace(errMsg), maxSubscriptionErrorRunes)
	_, err := s.db.Exec(
		`UPDATE job_subscriptions SET status = ?, error = ? WHERE id = ?`,
		SubStatusFailed, errMsg, id,
	)
	if err != nil {
		return fmt.Errorf("notify: mark subscription %d failed: %w", id, err)
	}
	return nil
}

// DeletePendingByJob 清理指定任务尚未发送（status = 'pending'）的订阅记录，返回删除行数。
func (s *Store) DeletePendingByJob(jobID string) (int64, error) {
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return 0, nil
	}
	res, err := s.db.Exec(
		`DELETE FROM job_subscriptions WHERE job_id = ? AND status = ?`,
		jobID, SubStatusPending,
	)
	if err != nil {
		return 0, fmt.Errorf("notify: delete pending subscriptions for job %s failed: %w", jobID, err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSubscription(sc rowScanner) (*JobSubscription, error) {
	var (
		sub       JobSubscription
		sentAt    int64
		createdAt int64
	)
	if err := sc.Scan(
		&sub.ID,
		&sub.JobID,
		&sub.UserID,
		&sub.MPOpenID,
		&sub.TemplateID,
		&sub.PagePath,
		&sub.Status,
		&sub.Error,
		&sentAt,
		&createdAt,
	); err != nil {
		return nil, err
	}
	if sentAt > 0 {
		sub.SentAt = time.Unix(sentAt, 0).UTC()
	}
	if createdAt > 0 {
		sub.CreatedAt = time.Unix(createdAt, 0).UTC()
	}
	return &sub, nil
}

func truncateRunes(s string, max int) string {
	if max <= 0 || s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
