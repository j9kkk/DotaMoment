package jobs

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
)

// ShowcaseRequireApprovalFromEnv 读取 SHOWCASE_REQUIRE_APPROVAL 环境变量（默认 false）。
func ShowcaseRequireApprovalFromEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SHOWCASE_REQUIRE_APPROVAL"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// ShowcaseRenderOptions 是广场作品供“一键做同款”复用的轻量渲染选项。
type ShowcaseRenderOptions struct {
	BGM         string `json:"bgm,omitempty"`
	Quality     string `json:"quality,omitempty"`
	ShowCallout *bool  `json:"show_callout,omitempty"`
}

// ShowcaseItem 是 GET /api/showcase 返回的单条广场作品视图。
type ShowcaseItem struct {
	JobID          string                 `json:"job_id"`
	ShareToken     string                 `json:"share_token,omitempty"`
	AuthorNickname string                 `json:"author_nickname"`
	TemplateID     string                 `json:"template_id"`
	TemplateName   string                 `json:"template_name"`
	Aspect         string                 `json:"aspect"`
	HeroName       string                 `json:"hero_name"`
	HeroCN         string                 `json:"hero_cn"`
	Kills          int                    `json:"kills"`
	Deaths         int                    `json:"deaths"`
	Assists        int                    `json:"assists"`
	Win            *bool                  `json:"win,omitempty"`
	TopLabelCN     string                 `json:"top_label_cn"`
	TopSummary     string                 `json:"top_summary,omitempty"`
	ClipCount      int                    `json:"clip_count"`
	VideoURL       string                 `json:"video_url"`
	PosterURL      string                 `json:"poster_url,omitempty"`
	CoverURL       string                 `json:"cover_url,omitempty"`
	IsFeatured     bool                   `json:"is_featured"`
	ViewCount      int                    `json:"view_count"`
	LikeCount      int                    `json:"like_count"`
	LikedByMe      bool                   `json:"liked_by_me"`
	RenderOptions  *ShowcaseRenderOptions `json:"render_options,omitempty"`
	CreatedAt      time.Time              `json:"created_at"`
}

// SetJobPublish 更新已完成任务的公开投稿状态；撤回公开时同步取消精选标记。
func (s *Store) SetJobPublish(jobID string, isPublic bool) (*Job, error) {
	id := strings.TrimSpace(jobID)
	if id == "" {
		return nil, ErrNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var (
		status        string
		isFeaturedInt int
	)
	err = tx.QueryRow(`SELECT status, is_featured FROM jobs WHERE id = ?`, id).Scan(&status, &isFeaturedInt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if status != StatusDone {
		return nil, ErrJobNotDone
	}

	pubInt := 0
	if isPublic {
		pubInt = 1
	} else {
		isFeaturedInt = 0
	}
	if _, err := tx.Exec(
		`UPDATE jobs SET is_public = ?, is_featured = ?, updated_at = ? WHERE id = ?`,
		pubInt, isFeaturedInt, time.Now().Unix(), id,
	); err != nil {
		return nil, err
	}

	row := tx.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id)
	job, err := scanJob(row)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return job, nil
}

// AdminSetJobShowcase 由管理员设置任务的公开与精选状态。
func (s *Store) AdminSetJobShowcase(jobID string, isFeatured, isPublic *bool) (*Job, error) {
	id := strings.TrimSpace(jobID)
	if id == "" {
		return nil, ErrNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var (
		status     string
		curPubInt  int
		curFeatInt int
	)
	err = tx.QueryRow(`SELECT status, is_public, is_featured FROM jobs WHERE id = ?`, id).Scan(&status, &curPubInt, &curFeatInt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	newPub := curPubInt != 0
	newFeat := curFeatInt != 0
	if isPublic != nil {
		newPub = *isPublic
		if !newPub && isFeatured == nil {
			newFeat = false
		}
	}
	if isFeatured != nil {
		newFeat = *isFeatured
		if newFeat && isPublic == nil {
			newPub = true
		}
	}
	if (newPub || newFeat) && status != StatusDone {
		return nil, ErrJobNotDone
	}
	if !newPub {
		newFeat = false
	}

	pubInt, featInt := 0, 0
	if newPub {
		pubInt = 1
	}
	if newFeat {
		featInt = 1
	}
	if _, err := tx.Exec(
		`UPDATE jobs SET is_public = ?, is_featured = ?, updated_at = ? WHERE id = ?`,
		pubInt, featInt, time.Now().Unix(), id,
	); err != nil {
		return nil, err
	}

	row := tx.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id)
	job, err := scanJob(row)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return job, nil
}

// ListPublicShowcaseJobs 查询符合广场展示条件的全部公开已完成任务（按 sortMode 排序）。
func (s *Store) ListPublicShowcaseJobs(sortMode string, requireApproval bool) ([]*Job, error) {
	where := `WHERE status = ? AND media_expired_at = '' AND is_public = 1`
	if requireApproval {
		where += ` AND is_featured = 1`
	}
	var orderBy string
	switch strings.ToLower(strings.TrimSpace(sortMode)) {
	case "hot":
		orderBy = `ORDER BY (like_count * 3 + view_count) DESC, is_featured DESC, created_at DESC, rowid DESC`
	case "latest":
		orderBy = `ORDER BY created_at DESC, rowid DESC`
	default:
		orderBy = `ORDER BY is_featured DESC, (like_count * 3 + view_count) DESC, created_at DESC, rowid DESC`
	}

	rows, err := s.db.Query(`SELECT `+jobColumns+` FROM jobs `+where+` `+orderBy, StatusDone)
	if err != nil {
		return nil, err
	}
	out := make([]*Job, 0)
	for rows.Next() {
		j, serr := scanJob(rows)
		if serr != nil {
			_ = rows.Close()
			return nil, serr
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, nil
}

// ToggleJobLike 原子切换或设置指定 actor 对任务的点赞状态，并返回最新状态与点赞总数。
func (s *Store) ToggleJobLike(jobID, actorKey string, desired *bool) (bool, int, error) {
	id := strings.TrimSpace(jobID)
	actor := strings.TrimSpace(actorKey)
	if id == "" || actor == "" {
		return false, 0, ErrNotFound
	}

	tx, err := s.db.Begin()
	if err != nil {
		return false, 0, err
	}
	defer tx.Rollback()

	var (
		status    string
		likeCount int
	)
	err = tx.QueryRow(`SELECT status, like_count FROM jobs WHERE id = ?`, id).Scan(&status, &likeCount)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, ErrNotFound
	}
	if err != nil {
		return false, 0, err
	}
	if status != StatusDone {
		return false, 0, ErrJobNotDone
	}

	var one int
	err = tx.QueryRow(`SELECT 1 FROM job_likes WHERE job_id = ? AND actor_key = ? LIMIT 1`, id, actor).Scan(&one)
	exists := false
	if err == nil {
		exists = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, 0, err
	}

	target := !exists
	if desired != nil {
		target = *desired
	}

	if target && !exists {
		if _, err := tx.Exec(
			`INSERT INTO job_likes (job_id, actor_key, created_at) VALUES (?, ?, ?)`,
			id, actor, time.Now().UTC().Unix(),
		); err != nil {
			return false, 0, err
		}
		if _, err := tx.Exec(`UPDATE jobs SET like_count = like_count + 1 WHERE id = ?`, id); err != nil {
			return false, 0, err
		}
		likeCount++
	} else if !target && exists {
		if _, err := tx.Exec(`DELETE FROM job_likes WHERE job_id = ? AND actor_key = ?`, id, actor); err != nil {
			return false, 0, err
		}
		if _, err := tx.Exec(`UPDATE jobs SET like_count = MAX(0, like_count - 1) WHERE id = ?`, id); err != nil {
			return false, 0, err
		}
		if likeCount > 0 {
			likeCount--
		}
	}

	if err := tx.Commit(); err != nil {
		return false, 0, err
	}
	return target, likeCount, nil
}

// RecordJobView 原子记录单次浏览（按 actor_key + job_id + bucket_hour 小时去重），并返回最新浏览总数。
func (s *Store) RecordJobView(jobID, actorKey string, now time.Time) (int, bool, error) {
	id := strings.TrimSpace(jobID)
	actor := strings.TrimSpace(actorKey)
	if id == "" || actor == "" {
		return 0, false, ErrNotFound
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.UTC().Unix()
	bucketHour := nowUnix / 3600

	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()

	var (
		status    string
		viewCount int
	)
	err = tx.QueryRow(`SELECT status, view_count FROM jobs WHERE id = ?`, id).Scan(&status, &viewCount)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, ErrNotFound
	}
	if err != nil {
		return 0, false, err
	}
	if status != StatusDone {
		return 0, false, ErrJobNotDone
	}

	res, err := tx.Exec(
		`INSERT OR IGNORE INTO job_views (job_id, actor_key, bucket_hour, created_at) VALUES (?, ?, ?, ?)`,
		id, actor, bucketHour, nowUnix,
	)
	if err != nil {
		return 0, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	counted := false
	if n == 1 {
		counted = true
		if _, err := tx.Exec(`UPDATE jobs SET view_count = view_count + 1 WHERE id = ?`, id); err != nil {
			return 0, false, err
		}
		viewCount++
	}

	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return viewCount, counted, nil
}

// LikedJobIDs 批量查询 actor 已点赞的任务 ID 集合（严格先关闭 rows）。
func (s *Store) LikedJobIDs(actorKey string, jobIDs []string) (map[string]bool, error) {
	result := make(map[string]bool)
	actor := strings.TrimSpace(actorKey)
	if actor == "" || len(jobIDs) == 0 {
		return result, nil
	}
	wanted := make(map[string]struct{}, len(jobIDs))
	for _, id := range jobIDs {
		if id != "" {
			wanted[id] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return result, nil
	}
	rows, err := s.db.Query(`SELECT job_id FROM job_likes WHERE actor_key = ?`, actor)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var jid string
		if serr := rows.Scan(&jid); serr != nil {
			_ = rows.Close()
			return nil, serr
		}
		if _, ok := wanted[jid]; ok {
			result[jid] = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Server) isJobPublicShowcase(job *Job) bool {
	if job == nil || job.Status != StatusDone || job.MediaExpired || strings.TrimSpace(job.MediaExpiredAt) != "" {
		return false
	}
	if !job.IsPublic {
		return false
	}
	if s.ShowcaseRequireApproval && !job.IsFeatured {
		return false
	}
	return true
}

func (s *Server) showcaseActorKey(r *http.Request) string {
	if r == nil {
		return "anon"
	}
	id := auth.IdentityFromContext(r.Context())
	if id.Authenticated && id.User != nil && strings.TrimSpace(id.User.ID) != "" {
		return "u:" + strings.TrimSpace(id.User.ID)
	}
	if gid := strings.TrimSpace(id.GuestID); gid != "" {
		return "g:" + gid
	}
	ip := ClientIP(r, s.TrustProxyHeaders)
	if ip == "" {
		return "anon"
	}
	sum := sha256.Sum256([]byte(ip))
	return "ip:" + hex.EncodeToString(sum[:8])
}

func (s *Server) populateLikedByMe(r *http.Request, list ...*Job) {
	if s == nil || s.Store == nil || len(list) == 0 {
		return
	}
	ids := make([]string, 0, len(list))
	for _, j := range list {
		if j != nil && j.ID != "" {
			ids = append(ids, j.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	likedMap, err := s.Store.LikedJobIDs(s.showcaseActorKey(r), ids)
	if err != nil {
		return
	}
	for _, j := range list {
		if j != nil {
			j.LikedByMe = likedMap[j.ID]
		}
	}
}

func (s *Server) handlePublishJob(w http.ResponseWriter, r *http.Request) {
	if auth.AuthErrorFromContext(r.Context()) == auth.AuthErrorUserBanned {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"code":  auth.AuthErrorUserBanned,
			"error": "账号已被封禁，无法继续操作",
		})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	job, err := s.Store.Get(id)
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	if !s.authorizeJobWrite(r, job) {
		writeJSON(w, http.StatusForbidden, billing.APIError{
			Error: "无权修改该任务的公开状态",
			Code:  "FORBIDDEN",
		})
		return
	}
	if job.Status != StatusDone {
		writeJSON(w, http.StatusConflict, billing.APIError{
			Error: "仅已完成的成片可投稿至广场",
			Code:  "JOB_NOT_DONE",
		})
		return
	}

	defer r.Body.Close()
	var req struct {
		IsPublic bool `json:"is_public"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}

	updated, err := s.Store.SetJobPublish(id, req.IsPublic)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeErr(w, http.StatusNotFound, "任务不存在")
		case errors.Is(err, ErrJobNotDone):
			writeJSON(w, http.StatusConflict, billing.APIError{
				Error: "仅已完成的成片可投稿至广场",
				Code:  "JOB_NOT_DONE",
			})
		default:
			writeErr(w, http.StatusInternalServerError, "更新投稿状态失败: "+err.Error())
		}
		return
	}
	pendingReview := updated.IsPublic && s.ShowcaseRequireApproval && !updated.IsFeatured
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"job_id":         updated.ID,
		"is_public":      updated.IsPublic,
		"is_featured":    updated.IsFeatured,
		"pending_review": pendingReview,
	})
}

func (s *Server) handleListShowcase(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sortMode := strings.ToLower(strings.TrimSpace(q.Get("sort")))
	if sortMode != "featured" && sortMode != "hot" && sortMode != "latest" {
		sortMode = "featured"
	}
	aspectFilter := strings.TrimSpace(q.Get("aspect"))
	heroFilter := strings.ToLower(strings.TrimSpace(q.Get("hero")))
	limit := 20
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			limit = v
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			offset = v
		}
	}

	allJobs, err := s.Store.ListPublicShowcaseJobs(sortMode, s.ShowcaseRequireApproval)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "查询公开广场失败: "+err.Error())
		return
	}

	templates, _, _ := s.templates()
	tplMap := make(map[string]Template, len(templates))
	for _, tpl := range templates {
		tplMap[tpl.ID] = tpl
	}

	filtered := make([]*Job, 0, len(allJobs))
	for _, j := range allJobs {
		aspect := resolveJobAspect(j.TemplateID, tplMap)
		if aspectFilter != "" && aspectFilter != "all" && aspect != aspectFilter {
			continue
		}
		if heroFilter != "" {
			var hn, hcn string
			if j.Highlights != nil {
				hn = strings.ToLower(j.Highlights.HeroName)
				hcn = strings.ToLower(j.Highlights.HeroCN)
			}
			if !strings.Contains(hn, heroFilter) && !strings.Contains(hcn, heroFilter) {
				continue
			}
		}
		filtered = append(filtered, j)
	}

	total := len(filtered)
	start := offset
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	pageJobs := filtered[start:end]

	pageIDs := make([]string, 0, len(pageJobs))
	for _, j := range pageJobs {
		pageIDs = append(pageIDs, j.ID)
	}
	likedMap, _ := s.Store.LikedJobIDs(s.showcaseActorKey(r), pageIDs)

	authorCache := make(map[string]string)
	items := make([]ShowcaseItem, 0, len(pageJobs))
	for _, j := range pageJobs {
		s.decorateJobMediaURLs(j, "")
		tplName := j.TemplateID
		if tpl, ok := tplMap[j.TemplateID]; ok && strings.TrimSpace(tpl.Name) != "" {
			tplName = tpl.Name
		}
		aspect := resolveJobAspect(j.TemplateID, tplMap)
		authorNick := s.resolveAuthorNickname(j.UserID, authorCache)

		item := ShowcaseItem{
			JobID:          j.ID,
			ShareToken:     j.ShareToken,
			AuthorNickname: authorNick,
			TemplateID:     j.TemplateID,
			TemplateName:   tplName,
			Aspect:         aspect,
			VideoURL:       j.VideoURL,
			PosterURL:      j.PosterURL,
			CoverURL:       j.CoverURL,
			IsFeatured:     j.IsFeatured,
			ViewCount:      j.ViewCount,
			LikeCount:      j.LikeCount,
			LikedByMe:      likedMap[j.ID],
			CreatedAt:      j.CreatedAt.UTC(),
		}
		if j.RenderOptions != nil {
			ro := &ShowcaseRenderOptions{
				BGM:         j.RenderOptions.BGM,
				Quality:     j.RenderOptions.Quality,
				ShowCallout: j.RenderOptions.ShowCallout,
			}
			item.RenderOptions = ro
		}
		if h := j.Highlights; h != nil {
			item.HeroName = h.HeroName
			item.HeroCN = h.HeroCN
			item.Kills = h.Kills
			item.Deaths = h.Deaths
			item.Assists = h.Assists
			item.Win = h.Win
			item.ClipCount = len(h.Clips)
			if len(h.Clips) > 0 {
				best := h.Clips[0]
				for _, c := range h.Clips[1:] {
					if c.Score > best.Score {
						best = c
					}
				}
				lbl := strings.TrimSpace(best.LabelCN)
				if lbl == "" {
					if best.Type != "" {
						lbl = analyzer.ClipLabelCN(best.Type)
					} else {
						lbl = analyzer.ClipLabelCN(best.Label)
					}
				}
				item.TopLabelCN = lbl
				item.TopSummary = strings.TrimSpace(best.Summary)
			}
		}
		items = append(items, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"items":            items,
		"total":            total,
		"require_approval": s.ShowcaseRequireApproval,
	})
}

func (s *Server) handleToggleShowcaseLike(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	job, err := s.Store.Get(id)
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	if allowed, _, _ := s.authorizeJobRead(r, job); !allowed {
		writeJSON(w, http.StatusForbidden, billing.APIError{
			Error: "无权操作该作品",
			Code:  "FORBIDDEN",
		})
		return
	}
	if job.Status != StatusDone {
		writeJSON(w, http.StatusConflict, billing.APIError{
			Error: "仅已完成的成片支持点赞",
			Code:  "JOB_NOT_DONE",
		})
		return
	}

	var req struct {
		Like *bool `json:"like"`
	}
	if r.Body != nil {
		defer r.Body.Close()
		raw, rerr := io.ReadAll(io.LimitReader(r.Body, 16<<10))
		if rerr != nil {
			writeErr(w, http.StatusBadRequest, "读取请求体失败")
			return
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
				return
			}
		}
	}

	liked, likeCount, err := s.Store.ToggleJobLike(id, s.showcaseActorKey(r), req.Like)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "任务不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "点赞操作失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"job_id":     id,
		"liked":      liked,
		"like_count": likeCount,
	})
}

func (s *Server) handleRecordShowcaseView(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	job, err := s.Store.Get(id)
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}
	if allowed, _, _ := s.authorizeJobRead(r, job); !allowed {
		writeJSON(w, http.StatusForbidden, billing.APIError{
			Error: "无权访问该作品",
			Code:  "FORBIDDEN",
		})
		return
	}
	if job.Status != StatusDone {
		writeJSON(w, http.StatusConflict, billing.APIError{
			Error: "仅已完成的成片统计浏览量",
			Code:  "JOB_NOT_DONE",
		})
		return
	}

	viewCount, _, err := s.Store.RecordJobView(id, s.showcaseActorKey(r), time.Now())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusNotFound, "任务不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "记录浏览量失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"job_id":     id,
		"view_count": viewCount,
	})
}

func resolveJobAspect(templateID string, tplMap map[string]Template) string {
	if tpl, ok := tplMap[templateID]; ok && strings.TrimSpace(tpl.Aspect) != "" {
		return tpl.Aspect
	}
	if strings.Contains(templateID, "9x16") {
		return "9:16"
	}
	return "16:9"
}

func (s *Server) resolveAuthorNickname(userID string, cache map[string]string) string {
	uid := strings.TrimSpace(userID)
	if uid == "" || strings.HasPrefix(uid, "guest:") {
		return "匿名创作者"
	}
	if nick, ok := cache[uid]; ok {
		return nick
	}
	nick := "Dota 创作者"
	if s.AuthStore != nil {
		if u, err := s.AuthStore.GetUserByID(uid); err == nil && u != nil && strings.TrimSpace(u.Nickname) != "" {
			nick = strings.TrimSpace(u.Nickname)
		}
	}
	cache[uid] = nick
	return nick
}
