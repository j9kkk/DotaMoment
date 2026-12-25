package jobs

import (
	"context"
	"database/sql"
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
	defaultMasterPresignTTL  = 15 * time.Minute
	defaultMasterTapeTTLDays = 7
)

var (
	masterClipFileRe = regexp.MustCompile(`^clip-\d{2,3}\.mp4$`)
	masterHashRe     = regexp.MustCompile(`^[a-f0-9]{16,64}$`)
)

// MasterTape 描述本地或对象存储中的干净母带索引记录（统一表 master_tapes）。
type MasterTape struct {
	TapeKey                string
	MatchID                int64
	Steam32ID              int64
	StorageBackend         string
	NodeID                 string
	LocalDir               string
	HUDMode                string
	Size                   string
	FPS                    int
	RecorderProfileHash    string
	ClipsHash              string
	StoragePrefix          string
	ManifestJSON           string
	HighlightsSnapshotJSON string
	AnalysisID             string
	AnalyzerVersion        string
	Status                 string
	TotalBytes             int64
	CreatedAt              time.Time
	ExpiresAt              time.Time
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
	return normalizeCameraCueMode(raw)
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

// canonicalCuesJSON 将 CameraCue 列表规范化为紧凑 JSON 元组数组，按 (at_ms, mode, slot, shoulder) 升序。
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

// MatchesLocalMasterTape 精确校验本地母带目录是否与 job.Highlights 的录制参数、片段 ticks、镜头计划及文件完全一致。
func (s *Store) MatchesLocalMasterTape(job *Job) bool {
	if s == nil {
		return false
	}
	d := s.DefaultMasterTapeService().Resolve(job, DefaultLocalNodeID, DefaultRecorderProfile())
	return d.Action == MasterActionReuseLocal
}

// UpsertMasterTape 幂等写入或更新 master_tapes，并返回同 (tape_key, storage_backend, node_id) 下被替代的旧 S3 记录（如有）。
func (s *Store) UpsertMasterTape(tape MasterTape) (*MasterTape, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store not initialized")
	}
	if tape.TapeKey == "" {
		tape.TapeKey = masterTapeKey(tape.MatchID, tape.Steam32ID)
	}
	if strings.TrimSpace(tape.StorageBackend) == "" {
		if strings.TrimSpace(tape.StoragePrefix) != "" {
			tape.StorageBackend = MasterBackendS3
		} else {
			tape.StorageBackend = MasterBackendLocal
		}
	}
	if strings.TrimSpace(tape.NodeID) == "" {
		if tape.StorageBackend == MasterBackendS3 {
			tape.NodeID = MasterBackendS3
		} else {
			tape.NodeID = DefaultLocalNodeID
		}
	}
	if strings.TrimSpace(tape.Status) == "" {
		tape.Status = MasterStatusActive
	}
	if strings.TrimSpace(tape.RecorderProfileHash) == "" {
		tape.RecorderProfileHash = ParseRecorderProfile(tape.HUDMode, tape.Size, tape.FPS, "").Hash()
	}
	if tape.CreatedAt.IsZero() {
		tape.CreatedAt = time.Now().UTC()
	}
	if tape.ExpiresAt.IsZero() {
		tape.ExpiresAt = tape.CreatedAt.Add(defaultMasterTapeTTLDays * 24 * time.Hour)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var old *MasterTape
	// 仅在同一联合唯一键被覆盖时查出旧记录返回，绝不误删同一对局其他共存的活跃 S3 母带版本。
	row := tx.QueryRow(`
		SELECT tape_key, match_id, steam32_id, storage_backend, node_id, local_dir,
		       hud_mode, size, fps, recorder_profile_hash, clips_hash, storage_prefix,
		       manifest_json, highlights_snapshot_json, analysis_id, analyzer_version,
		       status, total_bytes, created_at, expires_at
		FROM master_tapes
		WHERE match_id = ? AND steam32_id = ? AND clips_hash = ? AND recorder_profile_hash = ? AND storage_backend = ? AND node_id = ?
		LIMIT 1
	`, tape.MatchID, tape.Steam32ID, tape.ClipsHash, tape.RecorderProfileHash, tape.StorageBackend, tape.NodeID)
	if prev, serr := scanMasterTape(row); serr == nil {
		old = prev
	} else if !errors.Is(serr, sql.ErrNoRows) {
		return nil, serr
	}

	_, err = tx.Exec(`
		INSERT INTO master_tapes (
			tape_key, match_id, steam32_id, storage_backend, node_id, local_dir,
			hud_mode, size, fps, recorder_profile_hash, clips_hash, storage_prefix,
			manifest_json, highlights_snapshot_json, analysis_id, analyzer_version,
			status, total_bytes, created_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(match_id, steam32_id, clips_hash, recorder_profile_hash, storage_backend, node_id) DO UPDATE SET
			local_dir = excluded.local_dir,
			hud_mode = excluded.hud_mode,
			size = excluded.size,
			fps = excluded.fps,
			storage_prefix = excluded.storage_prefix,
			manifest_json = excluded.manifest_json,
			highlights_snapshot_json = CASE
				WHEN excluded.highlights_snapshot_json != '' THEN excluded.highlights_snapshot_json
				ELSE master_tapes.highlights_snapshot_json
			END,
			analysis_id = CASE
				WHEN excluded.analysis_id != '' THEN excluded.analysis_id
				ELSE master_tapes.analysis_id
			END,
			analyzer_version = CASE
				WHEN excluded.analyzer_version != '' THEN excluded.analyzer_version
				ELSE master_tapes.analyzer_version
			END,
			status = excluded.status,
			total_bytes = excluded.total_bytes,
			created_at = excluded.created_at,
			expires_at = excluded.expires_at
	`,
		tape.TapeKey, tape.MatchID, tape.Steam32ID, tape.StorageBackend, tape.NodeID, tape.LocalDir,
		tape.HUDMode, tape.Size, tape.FPS, tape.RecorderProfileHash, tape.ClipsHash, tape.StoragePrefix,
		tape.ManifestJSON, tape.HighlightsSnapshotJSON, tape.AnalysisID, tape.AnalyzerVersion,
		tape.Status, tape.TotalBytes, tape.CreatedAt.Unix(), tape.ExpiresAt.Unix(),
	)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return old, nil
}

// GetMasterTape 查询未过期的最新 S3 远端母带索引记录。
func (s *Store) GetMasterTape(matchID, steam32ID int64, now time.Time) (*MasterTape, error) {
	return s.GetMasterTapeBySignature(matchID, steam32ID, "", now)
}

// GetMasterTapeBySignature 按可选 signature（clips_hash）精确查询未过期的 S3 远端母带记录；
// signature 为空时返回最新一条活跃 S3 母带记录。
func (s *Store) GetMasterTapeBySignature(matchID, steam32ID int64, signature string, now time.Time) (*MasterTape, error) {
	if s == nil || s.db == nil || matchID <= 0 || steam32ID <= 0 {
		return nil, ErrNotFound
	}
	if now.IsZero() {
		now = time.Now()
	}
	sig := strings.TrimSpace(signature)
	var row *sql.Row
	if sig != "" {
		row = s.db.QueryRow(`
			SELECT tape_key, match_id, steam32_id, storage_backend, node_id, local_dir,
			       hud_mode, size, fps, recorder_profile_hash, clips_hash, storage_prefix,
			       manifest_json, highlights_snapshot_json, analysis_id, analyzer_version,
			       status, total_bytes, created_at, expires_at
			FROM master_tapes
			WHERE match_id = ? AND steam32_id = ? AND clips_hash = ? AND storage_backend = ? AND status = ? AND expires_at > ?
			ORDER BY created_at DESC, id DESC
			LIMIT 1
		`, matchID, steam32ID, sig, MasterBackendS3, MasterStatusActive, now.Unix())
	} else {
		row = s.db.QueryRow(`
			SELECT tape_key, match_id, steam32_id, storage_backend, node_id, local_dir,
			       hud_mode, size, fps, recorder_profile_hash, clips_hash, storage_prefix,
			       manifest_json, highlights_snapshot_json, analysis_id, analyzer_version,
			       status, total_bytes, created_at, expires_at
			FROM master_tapes
			WHERE match_id = ? AND steam32_id = ? AND storage_backend = ? AND status = ? AND expires_at > ?
			ORDER BY created_at DESC, id DESC
			LIMIT 1
		`, matchID, steam32ID, MasterBackendS3, MasterStatusActive, now.Unix())
	}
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

	rows, err := tx.Query(`
		SELECT tape_key, match_id, steam32_id, storage_backend, node_id, local_dir,
		       hud_mode, size, fps, recorder_profile_hash, clips_hash, storage_prefix,
		       manifest_json, highlights_snapshot_json, analysis_id, analyzer_version,
		       status, total_bytes, created_at, expires_at
		FROM master_tapes WHERE expires_at <= ?
	`, now.Unix())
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
	if err := sc.Scan(
		&t.TapeKey, &t.MatchID, &t.Steam32ID, &t.StorageBackend, &t.NodeID, &t.LocalDir,
		&t.HUDMode, &t.Size, &t.FPS, &t.RecorderProfileHash, &t.ClipsHash, &t.StoragePrefix,
		&t.ManifestJSON, &t.HighlightsSnapshotJSON, &t.AnalysisID, &t.AnalyzerVersion,
		&t.Status, &t.TotalBytes, &createdSec, &expiresSec,
	); err != nil {
		return nil, err
	}
	t.CreatedAt = time.Unix(createdSec, 0).UTC()
	t.ExpiresAt = time.Unix(expiresSec, 0).UTC()
	return &t, nil
}

func extractMasterFileNames(manifestJSON string) []string {
	var mf localMasterManifestV2
	manifestName := "timeline.json"
	if err := json.Unmarshal([]byte(manifestJSON), &mf); err == nil && mf.SchemaVersion == 2 {
		manifestName = "master.json"
	}
	files := []string{manifestName}
	seen := map[string]bool{manifestName: true}
	for _, c := range mf.Clips {
		name := filepath.Base(strings.TrimSpace(c.File))
		if masterClipFileRe.MatchString(name) && !seen[name] {
			seen[name] = true
			files = append(files, name)
		}
	}
	return files
}

func isAllowedMasterFilename(name string) bool {
	switch name {
	case "timeline.json", "master.json", "highlights.snapshot.json":
		return true
	default:
		return masterClipFileRe.MatchString(name)
	}
}

func (s *Server) masterPresigner() storage.MasterPresigner {
	if !s.MasterSyncEnabled || s.Storage == nil || s.Storage.Name() != storage.BackendS3 {
		return nil
	}
	p, _ := s.Storage.(storage.MasterPresigner)
	return p
}

// MasterTapes 返回绑定到 Server 的统一 MasterTapeService（支持 local + S3）。
func (s *Server) MasterTapes() *MasterTapeService {
	if s == nil {
		return nil
	}
	nodeID := strings.TrimSpace(s.LocalNodeID)
	if nodeID == "" {
		nodeID = DefaultLocalNodeID
	}
	return NewMasterTapeService(s.Store, func() bool {
		return s.masterPresigner() != nil
	}, nodeID)
}

// HasMasterTape 使用统一 MasterTapeService.Probe 粗查本地或远端母带可用性（供计费报价/ETA/预览共享）。
func (s *Server) HasMasterTape(matchID, steam32ID int64) bool {
	if s == nil || s.Store == nil {
		return false
	}
	return s.MasterTapes().Probe(matchID, steam32ID).Available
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
			if strings.HasSuffix(name, ".json") {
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

	var req struct {
		MatchID            int64            `json:"match_id"`
		Steam32ID          int64            `json:"steam32_id"`
		StorageBackend     string           `json:"storage_backend"`
		NodeID             string           `json:"node_id"`
		LocalDir           string           `json:"local_dir"`
		HUDMode            string           `json:"hud_mode"`
		Size               string           `json:"size"`
		FPS                int              `json:"fps"`
		RecorderProfile    *RecorderProfile `json:"recorder_profile"`
		ClipsHash          string           `json:"clips_hash"`
		Signature          string           `json:"signature"`
		StoragePrefix      string           `json:"storage_prefix"`
		Manifest           json.RawMessage  `json:"manifest"`
		HighlightsSnapshot json.RawMessage  `json:"highlights_snapshot"`
		AnalysisID         string           `json:"analysis_id"`
		AnalyzerVersion    string           `json:"analyzer_version"`
		TotalBytes         int64            `json:"total_bytes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体 JSON 无效")
		return
	}

	backend := strings.ToLower(strings.TrimSpace(req.StorageBackend))
	if backend == "" {
		if strings.TrimSpace(req.StoragePrefix) != "" {
			backend = MasterBackendS3
		} else if s.masterPresigner() == nil {
			// Backward-compat: when legacy S3-only caller posts without storage_backend while S3 is off, return enabled:false.
			if strings.TrimSpace(req.NodeID) == "" && strings.TrimSpace(req.LocalDir) == "" {
				writeJSON(w, http.StatusOK, map[string]any{"ok": false, "enabled": false})
				return
			}
			backend = MasterBackendLocal
		} else {
			backend = MasterBackendS3
		}
	}
	if backend == MasterBackendS3 && s.masterPresigner() == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "enabled": false})
		return
	}
	if backend != MasterBackendLocal && backend != MasterBackendS3 {
		writeErr(w, http.StatusBadRequest, "不支持的 storage_backend")
		return
	}

	sig := strings.TrimSpace(req.Signature)
	if sig == "" {
		sig = strings.TrimSpace(req.ClipsHash)
	}
	if req.MatchID <= 0 || req.Steam32ID <= 0 || !masterHashRe.MatchString(sig) || len(req.Manifest) == 0 {
		writeErr(w, http.StatusBadRequest, "母带登记参数无效")
		return
	}
	if backend == MasterBackendS3 {
		expectedPrefix := fmt.Sprintf("masters/%d_%d/%s/", req.MatchID, req.Steam32ID, sig)
		if req.StoragePrefix != expectedPrefix {
			writeErr(w, http.StatusBadRequest, "母带登记参数无效")
			return
		}
	}

	var prof RecorderProfile
	if req.RecorderProfile != nil {
		prof = req.RecorderProfile.Normalize()
	} else {
		prof = ParseRecorderProfile(req.HUDMode, req.Size, req.FPS, "")
	}

	ttlDays := s.ClipsTTLDays
	if ttlDays <= 0 {
		ttlDays = defaultMasterTapeTTLDays
	}
	tape, old, err := s.MasterTapes().Commit(MasterCommitInput{
		MatchID:                req.MatchID,
		Steam32ID:              req.Steam32ID,
		StorageBackend:         backend,
		NodeID:                 req.NodeID,
		LocalDir:               req.LocalDir,
		RecorderProfile:        prof,
		ClipsHash:              sig,
		StoragePrefix:          req.StoragePrefix,
		ManifestJSON:           string(req.Manifest),
		HighlightsSnapshotJSON: string(req.HighlightsSnapshot),
		AnalysisID:             req.AnalysisID,
		AnalyzerVersion:        req.AnalyzerVersion,
		TotalBytes:             req.TotalBytes,
		TTLDays:                ttlDays,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "保存母带索引失败: "+err.Error())
		return
	}
	if backend == MasterBackendS3 && old != nil && old.StoragePrefix != "" && old.StoragePrefix != tape.StoragePrefix {
		s.deleteMasterTapeS3Objects(*old)
	}
	if s.Metrics != nil {
		s.Metrics.IncMasterTapeEvent("sync_ok")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                    true,
		"tape_key":              tape.TapeKey,
		"storage_backend":       tape.StorageBackend,
		"node_id":               tape.NodeID,
		"recorder_profile_hash": tape.RecorderProfileHash,
		"expires_at":            tape.ExpiresAt.Format(time.RFC3339),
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
	sig := strings.TrimSpace(r.URL.Query().Get("signature"))
	if sig == "" {
		sig = strings.TrimSpace(r.URL.Query().Get("clips_hash"))
	}
	tape, err := s.Store.GetMasterTapeBySignature(matchID, steam32ID, sig, time.Now())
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
		"available":             true,
		"clips_hash":            tape.ClipsHash,
		"signature":             tape.ClipsHash,
		"recorder_profile_hash": tape.RecorderProfileHash,
		"hud_mode":              tape.HUDMode,
		"size":                  tape.Size,
		"fps":                   tape.FPS,
		"storage_prefix":        tape.StoragePrefix,
		"manifest":              json.RawMessage(tape.ManifestJSON),
		"files":                 files,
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
