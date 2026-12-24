package creator

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxPresetNameRunes = 32
	maxCustomTagRunes  = 32
	maxPresetTemplates = 4
	defaultPresetQual  = "social"
)

var (
	presetTemplateIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	presetBGMRe        = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

// CreatePresetInput 是创建创作者预设的请求载荷。
type CreatePresetInput struct {
	Name        string   `json:"name"`
	TemplateIDs []string `json:"template_ids"`
	Quality     string   `json:"quality"`
	BGM         string   `json:"bgm"`
	Watermark   *bool    `json:"watermark"`
	ShowCallout *bool    `json:"show_callout,omitempty"`
	CustomTag   string   `json:"custom_tag"`
	IsDefault   bool     `json:"is_default"`
}

// ValidateAndNormalize 校验并规范化预设输入；不合法时返回人类可读中文错误。
func (in CreatePresetInput) ValidateAndNormalize() (CreatePresetInput, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	nameRunes := utf8.RuneCountInString(out.Name)
	if nameRunes < 1 || nameRunes > maxPresetNameRunes {
		return out, fmt.Errorf("预设名称长度需为 1–%d 个字符", maxPresetNameRunes)
	}

	if len(in.TemplateIDs) < 1 || len(in.TemplateIDs) > maxPresetTemplates {
		return out, fmt.Errorf("模板数量需为 1–%d 个", maxPresetTemplates)
	}
	seen := make(map[string]struct{}, len(in.TemplateIDs))
	cleaned := make([]string, 0, len(in.TemplateIDs))
	for _, rawID := range in.TemplateIDs {
		id := strings.TrimSpace(rawID)
		if !presetTemplateIDRe.MatchString(id) {
			return out, fmt.Errorf("模板 ID %q 格式非法", rawID)
		}
		if _, dup := seen[id]; dup {
			return out, fmt.Errorf("模板 ID %q 重复", id)
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, id)
	}
	out.TemplateIDs = cleaned

	out.Quality = strings.TrimSpace(in.Quality)
	if out.Quality == "" {
		out.Quality = defaultPresetQual
	}
	if out.Quality != "social" && out.Quality != "high" {
		return out, fmt.Errorf("画质参数 %q 非法，仅支持 social 或 high", out.Quality)
	}

	out.BGM = strings.TrimSpace(in.BGM)
	if out.BGM != "" && !presetBGMRe.MatchString(out.BGM) {
		return out, fmt.Errorf("BGM 标识 %q 格式非法", out.BGM)
	}

	out.CustomTag = strings.TrimSpace(in.CustomTag)
	if utf8.RuneCountInString(out.CustomTag) > maxCustomTagRunes {
		return out, fmt.Errorf("自定义角标不能超过 %d 个字符", maxCustomTagRunes)
	}

	if in.Watermark != nil {
		v := *in.Watermark
		out.Watermark = &v
	}
	if in.ShowCallout != nil {
		v := *in.ShowCallout
		out.ShowCallout = &v
	}
	return out, nil
}

// PresetStore 负责 creator_presets 表的 SQLite 持久化（共享 data/jobs.db 连接）。
type PresetStore struct {
	db      *sql.DB
	nowFunc func() time.Time
}

// NewPresetStore 在共享 SQLite 数据库上初始化 creator_presets 表并返回 PresetStore。
func NewPresetStore(db *sql.DB) (*PresetStore, error) {
	if db == nil {
		return nil, errors.New("creator: preset store requires non-nil *sql.DB")
	}
	s := &PresetStore{
		db:      db,
		nowFunc: time.Now,
	}
	if err := s.Migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

// Migrate 幂等创建 creator_presets 表与索引（对齐 docs/phase4-spec.md §2.2.3）。
func (s *PresetStore) Migrate() error {
	const schema = `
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
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("creator: migrate creator_presets failed: %w", err)
	}
	if err := s.ensureColumn("creator_presets", "show_callout", "INTEGER"); err != nil {
		return fmt.Errorf("creator: migrate creator_presets.show_callout failed: %w", err)
	}
	return nil
}

func (s *PresetStore) ensureColumn(table, column, colDef string) error {
	rows, err := s.db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, colDef))
	return err
}

// SetClock 覆盖当前时间源（单测用）。
func (s *PresetStore) SetClock(fn func() time.Time) {
	if fn == nil {
		s.nowFunc = time.Now
		return
	}
	s.nowFunc = fn
}

func (s *PresetStore) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

// List 按默认优先、最近更新倒序返回用户全部预设（无记录时返回非 nil 空切片）。
func (s *PresetStore) List(userID string) ([]CreatorPreset, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return []CreatorPreset{}, nil
	}
	rows, err := s.db.Query(`
SELECT id, user_id, name, template_ids_json, quality, bgm, watermark, show_callout, custom_tag, is_default, created_at, updated_at
FROM creator_presets
WHERE user_id = ?
ORDER BY is_default DESC, updated_at DESC, id DESC
`, uid)
	if err != nil {
		return nil, fmt.Errorf("creator: list presets: %w", err)
	}
	defer rows.Close()

	items := make([]CreatorPreset, 0)
	for rows.Next() {
		p, err := scanPresetRow(rows)
		if err != nil {
			return nil, fmt.Errorf("creator: scan preset: %w", err)
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("creator: iterate presets: %w", err)
	}
	return items, nil
}

// Get 按 preset_id 查询单条预设，不存在返回 ErrPresetNotFound。
func (s *PresetStore) Get(presetID string) (*CreatorPreset, error) {
	id := strings.TrimSpace(presetID)
	if id == "" {
		return nil, ErrPresetNotFound
	}
	row := s.db.QueryRow(`
SELECT id, user_id, name, template_ids_json, quality, bgm, watermark, show_callout, custom_tag, is_default, created_at, updated_at
FROM creator_presets
WHERE id = ?
`, id)
	p, err := scanPresetRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPresetNotFound
		}
		return nil, fmt.Errorf("creator: get preset: %w", err)
	}
	return &p, nil
}

// Create 在单 SQLite 事务内校验上限（<= 10）、执行默认互斥并写入新预设。
func (s *PresetStore) Create(userID string, in CreatePresetInput) (*CreatorPreset, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil, errors.New("creator: user_id is required")
	}
	norm, err := in.ValidateAndNormalize()
	if err != nil {
		return nil, err
	}

	tplJSON, err := json.Marshal(norm.TemplateIDs)
	if err != nil {
		return nil, fmt.Errorf("creator: marshal template_ids: %w", err)
	}
	presetID, err := newPresetID()
	if err != nil {
		return nil, fmt.Errorf("creator: generate preset id: %w", err)
	}

	nowTime := s.now().UTC().Truncate(time.Second)
	nowUnix := nowTime.Unix()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("creator: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var count int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM creator_presets WHERE user_id = ?`, uid).Scan(&count); err != nil {
		return nil, fmt.Errorf("creator: count presets: %w", err)
	}
	if count >= MaxPresetsPerUser {
		return nil, ErrPresetLimit
	}

	if norm.IsDefault {
		if _, err := tx.Exec(
			`UPDATE creator_presets SET is_default = 0, updated_at = ? WHERE user_id = ? AND is_default = 1`,
			nowUnix, uid,
		); err != nil {
			return nil, fmt.Errorf("creator: clear default preset: %w", err)
		}
	}

	var wmVal sql.NullInt64
	if norm.Watermark != nil {
		wmVal.Valid = true
		if *norm.Watermark {
			wmVal.Int64 = 1
		}
	}
	var calloutVal sql.NullInt64
	if norm.ShowCallout != nil {
		calloutVal.Valid = true
		if *norm.ShowCallout {
			calloutVal.Int64 = 1
		}
	}
	isDefaultInt := 0
	if norm.IsDefault {
		isDefaultInt = 1
	}

	if _, err := tx.Exec(`
INSERT INTO creator_presets (
    id, user_id, name, template_ids_json, quality, bgm, watermark, show_callout, custom_tag, is_default, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`, presetID, uid, norm.Name, string(tplJSON), norm.Quality, norm.BGM, wmVal, calloutVal, norm.CustomTag, isDefaultInt, nowUnix, nowUnix); err != nil {
		return nil, fmt.Errorf("creator: insert preset: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("creator: commit preset: %w", err)
	}

	return &CreatorPreset{
		PresetID:    presetID,
		UserID:      uid,
		Name:        norm.Name,
		TemplateIDs: norm.TemplateIDs,
		Quality:     norm.Quality,
		BGM:         norm.BGM,
		Watermark:   norm.Watermark,
		ShowCallout: norm.ShowCallout,
		CustomTag:   norm.CustomTag,
		IsDefault:   norm.IsDefault,
		CreatedAt:   nowTime,
		UpdatedAt:   nowTime,
	}, nil
}

// Delete 校验预设存在性与归属权后删除；不存在返回 ErrPresetNotFound，无权返回 ErrPresetForbidden。
func (s *PresetStore) Delete(presetID, requesterID string, isAdmin bool) error {
	id := strings.TrimSpace(presetID)
	if id == "" {
		return ErrPresetNotFound
	}
	reqUID := strings.TrimSpace(requesterID)

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("creator: begin delete tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var ownerID string
	if err := tx.QueryRow(`SELECT user_id FROM creator_presets WHERE id = ?`, id).Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPresetNotFound
		}
		return fmt.Errorf("creator: lookup preset owner: %w", err)
	}
	if !isAdmin && ownerID != reqUID {
		return ErrPresetForbidden
	}
	if _, err := tx.Exec(`DELETE FROM creator_presets WHERE id = ?`, id); err != nil {
		return fmt.Errorf("creator: delete preset: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("creator: commit delete preset: %w", err)
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPresetRow(sc rowScanner) (CreatorPreset, error) {
	var (
		p            CreatorPreset
		tplJSON      string
		wmVal        sql.NullInt64
		calloutVal   sql.NullInt64
		isDefaultInt int
		createdUnix  int64
		updatedUnix  int64
	)
	if err := sc.Scan(
		&p.PresetID,
		&p.UserID,
		&p.Name,
		&tplJSON,
		&p.Quality,
		&p.BGM,
		&wmVal,
		&calloutVal,
		&p.CustomTag,
		&isDefaultInt,
		&createdUnix,
		&updatedUnix,
	); err != nil {
		return CreatorPreset{}, err
	}
	if err := json.Unmarshal([]byte(tplJSON), &p.TemplateIDs); err != nil || p.TemplateIDs == nil {
		p.TemplateIDs = []string{}
	}
	if wmVal.Valid {
		v := wmVal.Int64 != 0
		p.Watermark = &v
	}
	if calloutVal.Valid {
		v := calloutVal.Int64 != 0
		p.ShowCallout = &v
	}
	p.IsDefault = isDefaultInt != 0
	p.CreatedAt = time.Unix(createdUnix, 0).UTC()
	p.UpdatedAt = time.Unix(updatedUnix, 0).UTC()
	return p, nil
}

func newPresetID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "pr_" + hex.EncodeToString(b[:]), nil
}
