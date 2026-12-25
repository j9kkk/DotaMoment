package jobs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/storage"
)

const (
	masterTimelineSchemaVersion = 1
	defaultMasterPresignTTL     = 15 * time.Minute
	defaultMasterTapeTTLDays    = 7
)

var (
	masterClipFileRe = regexp.MustCompile(`^clip-\d{2,3}\.mp4$`)
	masterHashRe     = regexp.MustCompile(`^[a-f0-9]{16,64}$`)
)

// MasterTape 描述已同步至对象存储的跨节点干净母带索引记录。
type MasterTape struct {
	TapeKey       string
	MatchID       int64
	Steam32ID     int64
	HUDMode       string
	Size          string
	FPS           int
	ClipsHash     string
	StoragePrefix string
	ManifestJSON  string
	TotalBytes    int64
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// MasterSyncEnabledFromEnv 读取 MASTER_SYNC_ENABLED（默认 0）。
func MasterSyncEnabledFromEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MASTER_SYNC_ENABLED"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// WorkerCapabilityFromRequest 提取并规范化 X-Worker-Capability 请求头（缺失默认 full）。
func WorkerCapabilityFromRequest(r *http.Request) string {
	if r == nil {
		return WorkerCapFull
	}
	return NormalizeWorkerCapability(r.Header.Get("X-Worker-Capability"))
}

// WorkerAcceptReuseFromRequest 读取 X-Worker-Accept-Reuse 请求头（默认 true）。
func WorkerAcceptReuseFromRequest(r *http.Request) bool {
	if r == nil {
		return true
	}
	raw := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Worker-Accept-Reuse")))
	switch raw {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

func masterTapeKey(matchID, steam32ID int64) string {
	return fmt.Sprintf("%d_%d", matchID, steam32ID)
}

func normalizeClipCameraMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "player_view":
		return "player_view"
	default:
		return "hero_chase"
	}
}

func normalizeCameraCueMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "directed":
		return "directed"
	case "free":
		return "free"
	case "player_view":
		return "player_view"
	default:
		return "hero_chase"
	}
}

type canonicalCueTuple struct {
	atMS     int
	mode     string
	slot     int
	shoulder int
}

// canonicalCuesJSON 将 CameraCue 列表规范化为与 Python recorder.clips_signature 字节一致的紧凑 JSON 数组：
// [[at_ms,mode,slot_or_neg1,shoulder_0_or_1],...]（按 (at_ms,mode,slot,shoulder) 升序排列）；空切片返回 ""。
func canonicalCuesJSON(cues []analyzer.CameraCue) string {
	if len(cues) == 0 {
		return ""
	}
	tuples := make([]canonicalCueTuple, len(cues))
	for i, cue := range cues {
		slot := -1
		if cue.SubjectSlot != nil {
			slot = *cue.SubjectSlot
		}
		shoulder := 0
		if cue.ShoulderView {
			shoulder = 1
		}
		tuples[i] = canonicalCueTuple{
			atMS:     int(math.Round(cue.AtSec * 1000.0)),
			mode:     normalizeCameraCueMode(string(cue.Mode)),
			slot:     slot,
			shoulder: shoulder,
		}
	}
	sort.SliceStable(tuples, func(i, j int) bool {
		if tuples[i].atMS != tuples[j].atMS {
			return tuples[i].atMS < tuples[j].atMS
		}
		if tuples[i].mode != tuples[j].mode {
			return tuples[i].mode < tuples[j].mode
		}
		if tuples[i].slot != tuples[j].slot {
			return tuples[i].slot < tuples[j].slot
		}
		return tuples[i].shoulder < tuples[j].shoulder
	})
	arr := make([][4]any, len(tuples))
	for i, t := range tuples {
		arr[i] = [4]any{t.atMS, t.mode, t.slot, t.shoulder}
	}
	raw, err := json.Marshal(arr)
	if err != nil {
		return ""
	}
	return string(raw)
}

// ClipsSignature 计算高光片段集合的确定性 SHA-256 指纹（与 Python recorder.clips_signature 严格字节对齐）。
// 无 cues 时保持 "%s|%d|%d|%s" 原样以保证历史母带 100% 命中；含 cues 时追加 "|" + 规范化紧凑 JSON 元组数组。
func ClipsSignature(h *analyzer.Highlights) string {
	if h == nil || len(h.Clips) == 0 {
		return ""
	}
	var b strings.Builder
	for i, c := range h.Clips {
		if i > 0 {
			b.WriteByte('\n')
		}
		cam := "hero_chase"
		var cues []analyzer.CameraCue
		if c.Camera != nil {
			if c.Camera.Mode != "" {
				cam = normalizeClipCameraMode(string(c.Camera.Mode))
			}
			cues = c.Camera.Cues
		}
		fmt.Fprintf(&b, "%s|%d|%d|%s", strings.TrimSpace(c.ID), c.StartTick, c.EndTick, cam)
		if cj := canonicalCuesJSON(cues); cj != "" {
			b.WriteByte('|')
			b.WriteString(cj)
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

type localMasterTimeline struct {
	SchemaVersion int    `json:"schema_version"`
	HUDMode       string `json:"hud_mode"`
	Size          string `json:"size"`
	FPS           int    `json:"fps"`
	Clips         []struct {
		ID         string               `json:"id"`
		File       string               `json:"file"`
		StartTick  uint32               `json:"start_tick"`
		EndTick    uint32               `json:"end_tick"`
		CameraMode string               `json:"camera_mode"`
		CameraCues []analyzer.CameraCue `json:"camera_cues"`
		Camera     *struct {
			Mode string               `json:"mode"`
			Cues []analyzer.CameraCue `json:"cues"`
		} `json:"camera"`
	} `json:"clips"`
}

// MatchesLocalMasterTape 精确校验本地 data/clips/{match_id}_{steam32_id}/timeline.json
// 是否与 job.Highlights 的全部片段（id、start_tick、end_tick、camera_mode）及文件存在性完全一致。
func (s *Store) MatchesLocalMasterTape(job *Job) bool {
	if s == nil || job == nil || job.NeedsRecord || job.MatchID <= 0 || job.Steam32ID <= 0 {
		return false
	}
	if job.Highlights == nil || len(job.Highlights.Clips) == 0 {
		return false
	}
	dir := filepath.Join(s.ClipsDir(), masterTapeKey(job.MatchID, job.Steam32ID))
	raw, err := os.ReadFile(filepath.Join(dir, "timeline.json"))
	if err != nil {
		return false
	}
	var tl localMasterTimeline
	if err := json.Unmarshal(raw, &tl); err != nil {
		return false
	}
	if tl.SchemaVersion != masterTimelineSchemaVersion || len(tl.Clips) != len(job.Highlights.Clips) {
		return false
	}
	for i, want := range job.Highlights.Clips {
		got := tl.Clips[i]
		if got.ID != want.ID || got.StartTick != want.StartTick || got.EndTick != want.EndTick {
			return false
		}
		wantCam := "hero_chase"
		if want.Camera != nil && want.Camera.Mode != "" {
			wantCam = normalizeClipCameraMode(string(want.Camera.Mode))
		}
		gotCamRaw := got.CameraMode
		if gotCamRaw == "" && got.Camera != nil {
			gotCamRaw = got.Camera.Mode
		}
		if normalizeClipCameraMode(gotCamRaw) != wantCam {
			return false
		}
		var wantCues []analyzer.CameraCue
		if want.Camera != nil {
			wantCues = want.Camera.Cues
		}
		gotCues := got.CameraCues
		if got.Camera != nil && len(got.Camera.Cues) > 0 {
			gotCues = got.Camera.Cues
		}
		if canonicalCuesJSON(gotCues) != canonicalCuesJSON(wantCues) {
			return false
		}
		name := filepath.Base(strings.TrimSpace(got.File))
		if name == "" || !masterClipFileRe.MatchString(name) {
			return false
		}
		info, serr := os.Stat(filepath.Join(dir, name))
		if serr != nil || info.IsDir() || info.Size() <= 0 {
			return false
		}
	}
	return true
}

// UpsertMasterTape 写入或覆盖 master_tapes，并返回被覆盖的旧记录（如有，供外层异步清理旧 S3 文件）。
func (s *Store) UpsertMasterTape(tape MasterTape) (*MasterTape, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store not initialized")
	}
	if tape.TapeKey == "" {
		tape.TapeKey = masterTapeKey(tape.MatchID, tape.Steam32ID)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var old *MasterTape
	row := tx.QueryRow(`SELECT tape_key, match_id, steam32_id, hud_mode, size, fps, clips_hash, storage_prefix, manifest_json, total_bytes, created_at, expires_at FROM master_tapes WHERE tape_key = ?`, tape.TapeKey)
	if prev, serr := scanMasterTape(row); serr == nil {
		old = prev
	} else if !errors.Is(serr, sql.ErrNoRows) {
		return nil, serr
	}

	_, err = tx.Exec(`
		INSERT INTO master_tapes (tape_key, match_id, steam32_id, hud_mode, size, fps, clips_hash, storage_prefix, manifest_json, total_bytes, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tape_key) DO UPDATE SET
			hud_mode = excluded.hud_mode,
			size = excluded.size,
			fps = excluded.fps,
			clips_hash = excluded.clips_hash,
			storage_prefix = excluded.storage_prefix,
			manifest_json = excluded.manifest_json,
			total_bytes = excluded.total_bytes,
			created_at = excluded.created_at,
			expires_at = excluded.expires_at
	`, tape.TapeKey, tape.MatchID, tape.Steam32ID, tape.HUDMode, tape.Size, tape.FPS,
		tape.ClipsHash, tape.StoragePrefix, tape.ManifestJSON, tape.TotalBytes,
		tape.CreatedAt.Unix(), tape.ExpiresAt.Unix())
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return old, nil
}

// GetMasterTape 查询未过期的远端母带索引记录。
func (s *Store) GetMasterTape(matchID, steam32ID int64, now time.Time) (*MasterTape, error) {
	if s == nil || s.db == nil || matchID <= 0 || steam32ID <= 0 {
		return nil, ErrNotFound
	}
	if now.IsZero() {
		now = time.Now()
	}
	row := s.db.QueryRow(`SELECT tape_key, match_id, steam32_id, hud_mode, size, fps, clips_hash, storage_prefix, manifest_json, total_bytes, created_at, expires_at FROM master_tapes WHERE tape_key = ? AND expires_at > ?`,
		masterTapeKey(matchID, steam32ID), now.Unix())
	tape, err := scanMasterTape(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return tape, err
}

// PruneExpiredMasterTapes 删除已过期的 master_tapes 记录并返回被删列表（供调用方事务外清理 S3 对象）。
func (s *Store) PruneExpiredMasterTapes(now time.Time) ([]MasterTape, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT tape_key, match_id, steam32_id, hud_mode, size, fps, clips_hash, storage_prefix, manifest_json, total_bytes, created_at, expires_at FROM master_tapes WHERE expires_at <= ?`, now.Unix())
	if err != nil {
		return nil, err
	}
	var expired []MasterTape
	for rows.Next() {
		t, serr := scanMasterTape(rows)
		if serr != nil {
			rows.Close()
			return nil, serr
		}
		expired = append(expired, *t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	if len(expired) == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(`DELETE FROM master_tapes WHERE expires_at <= ?`, now.Unix()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return expired, nil
}

func scanMasterTape(sc interface{ Scan(...any) error }) (*MasterTape, error) {
	var (
		t          MasterTape
		createdSec int64
		expiresSec int64
	)
	if err := sc.Scan(&t.TapeKey, &t.MatchID, &t.Steam32ID, &t.HUDMode, &t.Size, &t.FPS,
		&t.ClipsHash, &t.StoragePrefix, &t.ManifestJSON, &t.TotalBytes, &createdSec, &expiresSec); err != nil {
		return nil, err
	}
	t.CreatedAt = time.Unix(createdSec, 0).UTC()
	t.ExpiresAt = time.Unix(expiresSec, 0).UTC()
	return &t, nil
}

func extractMasterFileNames(manifestJSON string) []string {
	files := []string{"timeline.json"}
	var tl localMasterTimeline
	if err := json.Unmarshal([]byte(manifestJSON), &tl); err != nil {
		return files
	}
	seen := map[string]bool{"timeline.json": true}
	for _, c := range tl.Clips {
		name := filepath.Base(strings.TrimSpace(c.File))
		if masterClipFileRe.MatchString(name) && !seen[name] {
			seen[name] = true
			files = append(files, name)
		}
	}
	return files
}

func isAllowedMasterFilename(name string) bool {
	if name == "timeline.json" {
		return true
	}
	return masterClipFileRe.MatchString(name)
}

func (s *Server) masterPresigner() storage.MasterPresigner {
	if !s.MasterSyncEnabled || s.Storage == nil || s.Storage.Name() != storage.BackendS3 {
		return nil
	}
	p, _ := s.Storage.(storage.MasterPresigner)
	return p
}

// matchJobMasterTape 判断任务是否命中本地或远端母带（排除 needs_record）。
func (s *Server) matchJobMasterTape(job *Job) (localHit bool, remoteTape *MasterTape) {
	if s == nil || s.Store == nil || job == nil || job.NeedsRecord {
		return false, nil
	}
	analyzer.NormalizeHighlightsCameras(job.Highlights)
	if s.Store.MatchesLocalMasterTape(job) {
		return true, nil
	}
	if s.masterPresigner() == nil {
		return false, nil
	}
	sig := ClipsSignature(job.Highlights)
	if sig == "" {
		return false, nil
	}
	tape, err := s.Store.GetMasterTape(job.MatchID, job.Steam32ID, time.Now())
	if err != nil || tape == nil {
		return false, nil
	}
	if tape.ClipsHash != sig {
		return false, nil
	}
	return false, tape
}

// handleReleaseJob 处理 POST /api/worker/jobs/{id}/release，无损释放 compose_only 无法处理的任务回队列。
func (s *Server) handleReleaseJob(w http.ResponseWriter, r *http.Request) {
	workerID := WorkerIDFromRequest(r)
	capName := WorkerCapabilityFromRequest(r)
	s.touchWorkerWithCapability(workerID, capName)

	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "缺少任务 ID")
		return
	}
	var req struct {
		Reason      string `json:"reason"`
		NeedsRecord *bool  `json:"needs_record"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req)
	needsRec := true
	if req.NeedsRecord != nil {
		needsRec = *req.NeedsRecord
	}

	s.finishMu.Lock()
	err := s.Store.ReleaseClaimedJob(id, workerID, needsRec)
	s.finishMu.Unlock()
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeErr(w, http.StatusNotFound, "任务不存在")
		case errors.Is(err, ErrNotRendering), errors.Is(err, ErrWorkerMismatch):
			writeErr(w, http.StatusConflict, "任务租约已变更，无法释放")
		default:
			writeErr(w, http.StatusInternalServerError, "释放任务失败: "+err.Error())
		}
		return
	}
	if s.Metrics != nil {
		s.Metrics.IncMasterTapeEvent("release")
	}
	s.logger().Info("worker released job back to queue",
		"job_id", id,
		"worker_id", workerID,
		"capability", capName,
		"reason", req.Reason,
		"needs_record", needsRec,
	)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"job_id":       id,
		"status":       StatusReadyToRender,
		"needs_record": needsRec,
	})
}

func (s *Server) handleMasterPresignUpload(w http.ResponseWriter, r *http.Request) {
	workerID := WorkerIDFromRequest(r)
	s.touchWorkerWithCapability(workerID, WorkerCapabilityFromRequest(r))

	presigner := s.masterPresigner()
	if presigner == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}

	var req struct {
		MatchID   int64  `json:"match_id"`
		Steam32ID int64  `json:"steam32_id"`
		ClipsHash string `json:"clips_hash"`
		Files     []struct {
			Name        string `json:"name"`
			ContentType string `json:"content_type"`
		} `json:"files"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体 JSON 无效")
		return
	}
	if req.MatchID <= 0 || req.Steam32ID <= 0 || !masterHashRe.MatchString(req.ClipsHash) || len(req.Files) == 0 || len(req.Files) > 32 {
		writeErr(w, http.StatusBadRequest, "母带上传参数无效")
		return
	}
	prefix := fmt.Sprintf("masters/%d_%d/%s/", req.MatchID, req.Steam32ID, req.ClipsHash)
	type uploadEntry struct {
		Name        string `json:"name"`
		Key         string `json:"key"`
		PutURL      string `json:"put_url"`
		ContentType string `json:"content_type"`
	}
	uploads := make([]uploadEntry, 0, len(req.Files))
	for _, f := range req.Files {
		name := strings.TrimSpace(f.Name)
		if !isAllowedMasterFilename(name) {
			writeErr(w, http.StatusBadRequest, "非法母带文件名: "+name)
			return
		}
		ct := strings.TrimSpace(f.ContentType)
		if ct == "" {
			if name == "timeline.json" {
				ct = "application/json"
			} else {
				ct = "video/mp4"
			}
		}
		key := prefix + name
		putURL, err := presigner.PresignPut(key, ct, defaultMasterPresignTTL)
		if err != nil {
			if s.Metrics != nil {
				s.Metrics.IncStorageOp("s3", "presign_put", "error")
			}
			writeErr(w, http.StatusInternalServerError, "签发母带上传链接失败: "+err.Error())
			return
		}
		if s.Metrics != nil {
			s.Metrics.IncStorageOp("s3", "presign_put", "ok")
		}
		uploads = append(uploads, uploadEntry{
			Name:        name,
			Key:         key,
			PutURL:      putURL,
			ContentType: ct,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":        true,
		"storage_prefix": prefix,
		"uploads":        uploads,
	})
}

func (s *Server) handleMasterCommit(w http.ResponseWriter, r *http.Request) {
	workerID := WorkerIDFromRequest(r)
	s.touchWorkerWithCapability(workerID, WorkerCapabilityFromRequest(r))

	if s.masterPresigner() == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "enabled": false})
		return
	}

	var req struct {
		MatchID       int64           `json:"match_id"`
		Steam32ID     int64           `json:"steam32_id"`
		HUDMode       string          `json:"hud_mode"`
		Size          string          `json:"size"`
		FPS           int             `json:"fps"`
		ClipsHash     string          `json:"clips_hash"`
		StoragePrefix string          `json:"storage_prefix"`
		Manifest      json.RawMessage `json:"manifest"`
		TotalBytes    int64           `json:"total_bytes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体 JSON 无效")
		return
	}
	expectedPrefix := fmt.Sprintf("masters/%d_%d/%s/", req.MatchID, req.Steam32ID, req.ClipsHash)
	if req.MatchID <= 0 || req.Steam32ID <= 0 || !masterHashRe.MatchString(req.ClipsHash) || req.StoragePrefix != expectedPrefix || len(req.Manifest) == 0 {
		writeErr(w, http.StatusBadRequest, "母带登记参数无效")
		return
	}

	ttlDays := s.ClipsTTLDays
	if ttlDays <= 0 {
		ttlDays = defaultMasterTapeTTLDays
	}
	now := time.Now().UTC()
	tape := MasterTape{
		TapeKey:       masterTapeKey(req.MatchID, req.Steam32ID),
		MatchID:       req.MatchID,
		Steam32ID:     req.Steam32ID,
		HUDMode:       strings.TrimSpace(req.HUDMode),
		Size:          strings.TrimSpace(req.Size),
		FPS:           req.FPS,
		ClipsHash:     req.ClipsHash,
		StoragePrefix: req.StoragePrefix,
		ManifestJSON:  string(req.Manifest),
		TotalBytes:    req.TotalBytes,
		CreatedAt:     now,
		ExpiresAt:     now.Add(time.Duration(ttlDays) * 24 * time.Hour),
	}
	old, err := s.Store.UpsertMasterTape(tape)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "保存母带索引失败: "+err.Error())
		return
	}
	if old != nil && old.StoragePrefix != "" && old.StoragePrefix != tape.StoragePrefix {
		s.deleteMasterTapeS3Objects(*old)
	}
	if s.Metrics != nil {
		s.Metrics.IncMasterTapeEvent("sync_ok")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"tape_key":   tape.TapeKey,
		"expires_at": tape.ExpiresAt.Format(time.RFC3339),
	})
}

func (s *Server) handleMasterPresignDownload(w http.ResponseWriter, r *http.Request) {
	workerID := WorkerIDFromRequest(r)
	s.touchWorkerWithCapability(workerID, WorkerCapabilityFromRequest(r))

	presigner := s.masterPresigner()
	if presigner == nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false})
		return
	}
	matchID, err1 := strconv.ParseInt(strings.TrimSpace(r.PathValue("match_id")), 10, 64)
	steam32ID, err2 := strconv.ParseInt(strings.TrimSpace(r.PathValue("steam32_id")), 10, 64)
	if err1 != nil || err2 != nil || matchID <= 0 || steam32ID <= 0 {
		writeErr(w, http.StatusBadRequest, "match_id 或 steam32_id 无效")
		return
	}
	tape, err := s.Store.GetMasterTape(matchID, steam32ID, time.Now())
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"available": false})
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "查询母带索引失败: "+err.Error())
		return
	}

	type downloadEntry struct {
		Name   string `json:"name"`
		GetURL string `json:"get_url"`
	}
	names := extractMasterFileNames(tape.ManifestJSON)
	files := make([]downloadEntry, 0, len(names))
	for _, name := range names {
		key := tape.StoragePrefix + name
		getURL, err := presigner.PresignGet(key, defaultMasterPresignTTL)
		if err != nil {
			if s.Metrics != nil {
				s.Metrics.IncStorageOp("s3", "presign_get", "error")
			}
			writeErr(w, http.StatusInternalServerError, "签发母带下载链接失败: "+err.Error())
			return
		}
		if s.Metrics != nil {
			s.Metrics.IncStorageOp("s3", "presign_get", "ok")
		}
		files = append(files, downloadEntry{Name: name, GetURL: getURL})
	}
	if s.Metrics != nil {
		s.Metrics.IncMasterTapeEvent("remote_hit")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"available":      true,
		"clips_hash":     tape.ClipsHash,
		"hud_mode":       tape.HUDMode,
		"size":           tape.Size,
		"fps":            tape.FPS,
		"storage_prefix": tape.StoragePrefix,
		"manifest":       json.RawMessage(tape.ManifestJSON),
		"files":          files,
	})
}

// DeleteMasterTapeS3Objects 在事务外尽力清理过期或被覆盖的远端母带 S3 对象。
func DeleteMasterTapeS3Objects(sp storage.Provider, tape MasterTape) {
	if sp == nil || sp.Name() != storage.BackendS3 || tape.StoragePrefix == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, name := range extractMasterFileNames(tape.ManifestJSON) {
		_ = sp.Delete(ctx, tape.StoragePrefix+name)
	}
}

func (s *Server) deleteMasterTapeS3Objects(tape MasterTape) {
	DeleteMasterTapeS3Objects(s.Storage, tape)
}
