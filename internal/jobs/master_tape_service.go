package jobs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

const (
	MasterBackendLocal = "local"
	MasterBackendS3    = "s3"

	MasterStatusActive  = "active"
	MasterStatusEvicted = "evicted"

	MasterActionReuseLocal = "reuse_local"
	MasterActionReuseS3    = "reuse_s3"
	MasterActionRecord     = "record"

	DefaultLocalNodeID = "local"
)

// RecorderProfile captures the exact recording geometry and HUD parameters
// that determine master-tape compatibility between Go and Python (D-05).
type RecorderProfile struct {
	Width           int    `json:"width"`
	Height          int    `json:"height"`
	FPS             int    `json:"fps"`
	HUDMode         string `json:"hud_mode"`
	GraphicsProfile string `json:"graphics_profile,omitempty"`
}

// DefaultRecorderProfile returns the canonical 1080p60 clean-HUD recording profile.
func DefaultRecorderProfile() RecorderProfile {
	return RecorderProfile{
		Width:   1920,
		Height:  1080,
		FPS:     60,
		HUDMode: "clean",
	}
}

// Normalize fills default dimensions/fps/hud_mode and trims strings.
func (p RecorderProfile) Normalize() RecorderProfile {
	out := p
	if out.Width <= 0 {
		out.Width = 1920
	}
	if out.Height <= 0 {
		out.Height = 1080
	}
	if out.FPS <= 0 {
		out.FPS = 60
	}
	out.HUDMode = strings.ToLower(strings.TrimSpace(out.HUDMode))
	if out.HUDMode == "" {
		out.HUDMode = "clean"
	}
	out.GraphicsProfile = strings.TrimSpace(out.GraphicsProfile)
	return out
}

// SizeString formats width and height as "WxH".
func (p RecorderProfile) SizeString() string {
	n := p.Normalize()
	return fmt.Sprintf("%dx%d", n.Width, n.Height)
}

// Hash returns the deterministic 64-char SHA-256 hex digest of the normalized profile.
func (p RecorderProfile) Hash() string {
	n := p.Normalize()
	raw, _ := json.Marshal(n)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ParseRecorderProfile parses legacy/wire (hud_mode, "WxH", fps, graphics_profile) into a RecorderProfile.
func ParseRecorderProfile(hudMode, size string, fps int, graphicsProfile string) RecorderProfile {
	p := DefaultRecorderProfile()
	if strings.TrimSpace(hudMode) != "" {
		p.HUDMode = hudMode
	}
	if fps > 0 {
		p.FPS = fps
	}
	if w, h, ok := parseSizeString(size); ok {
		p.Width = w
		p.Height = h
	}
	p.GraphicsProfile = graphicsProfile
	return p.Normalize()
}

func parseSizeString(raw string) (int, int, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	parts := strings.Split(s, "x")
	if len(parts) != 2 {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

// MasterDirective is the single authoritative master-tape reuse decision emitted
// in POST /api/worker/claim (strictly matching docs/schemas/claim_payload.v2.schema.json).
type MasterDirective struct {
	Action              string          `json:"action"`
	Signature           string          `json:"signature"`
	RecorderProfile     RecorderProfile `json:"recorder_profile"`
	RecorderProfileHash string          `json:"recorder_profile_hash"`
	NodeID              string          `json:"node_id,omitempty"`
	LocalDir            string          `json:"local_dir,omitempty"`
	RemoteKey           string          `json:"remote_key,omitempty"`
	RemoteURL           string          `json:"remote_url,omitempty"`
}

// MasterProbeResult summarizes coarse master-tape availability for billing, ETA, and preview.
type MasterProbeResult struct {
	Available       bool
	Backend         string
	NodeID          string
	Signature       string
	AnalysisID      string
	AnalyzerVersion string
	HasSnapshot     bool
}

// MasterCommitInput registers a completed local or S3 master tape into master_tapes.
type MasterCommitInput struct {
	MatchID                int64
	Steam32ID              int64
	StorageBackend         string // "local" | "s3"
	NodeID                 string // volume/node id for local; "s3" for s3
	LocalDir               string
	RecorderProfile        RecorderProfile
	ClipsHash              string
	StoragePrefix          string
	ManifestJSON           string
	HighlightsSnapshotJSON string
	AnalysisID             string
	AnalyzerVersion        string
	TotalBytes             int64
	TTLDays                int
	Now                    time.Time
}

type sigCameraCue struct {
	AtMS     int    `json:"at_ms"`
	Mode     string `json:"mode"`
	Slot     int    `json:"slot"`
	Shoulder int    `json:"shoulder"`
}

type sigCameraPlan struct {
	Mode string         `json:"mode"`
	Cues []sigCameraCue `json:"cues,omitempty"`
}

type sigClipEntry struct {
	StartTick uint32        `json:"start_tick"`
	EndTick   uint32        `json:"end_tick"`
	Camera    sigCameraPlan `json:"camera"`
}

type sigPayload struct {
	RecorderProfile RecorderProfile `json:"recorder_profile"`
	Clips           []sigClipEntry  `json:"clips"`
}

func canonicalSigCues(cues []analyzer.CameraCue) []sigCameraCue {
	if len(cues) == 0 {
		return nil
	}
	out := make([]sigCameraCue, len(cues))
	for i, cue := range cues {
		slot := -1
		if cue.SubjectSlot != nil {
			slot = *cue.SubjectSlot
		}
		shoulder := 0
		if cue.ShoulderView {
			shoulder = 1
		}
		out[i] = sigCameraCue{
			AtMS:     int(math.Round(cue.AtSec * 1000.0)),
			Mode:     normalizeCameraCueMode(string(cue.Mode)),
			Slot:     slot,
			Shoulder: shoulder,
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].AtMS != out[j].AtMS {
			return out[i].AtMS < out[j].AtMS
		}
		if out[i].Mode != out[j].Mode {
			return out[i].Mode < out[j].Mode
		}
		if out[i].Slot != out[j].Slot {
			return out[i].Slot < out[j].Slot
		}
		return out[i].Shoulder < out[j].Shoulder
	})
	return out
}

// ComputeClipsSignature computes the Go-only canonical SHA-256 master tape signature
// over {recorder_profile, clips[{start_tick, end_tick, camera}]} WITHOUT positional clip.id.
// This eliminates both Go/Python profile drift and positional ID invalidation avalanches.
func ComputeClipsSignature(h *analyzer.Highlights, profile RecorderProfile) string {
	if h == nil || len(h.Clips) == 0 {
		return ""
	}
	prof := profile.Normalize()
	entries := make([]sigClipEntry, len(h.Clips))
	for i, c := range h.Clips {
		camMode := "hero_chase"
		var cues []analyzer.CameraCue
		if c.Camera != nil {
			if c.Camera.Mode != "" {
				camMode = normalizeClipCameraMode(string(c.Camera.Mode))
			}
			cues = c.Camera.Cues
		}
		entries[i] = sigClipEntry{
			StartTick: c.StartTick,
			EndTick:   c.EndTick,
			Camera: sigCameraPlan{
				Mode: camMode,
				Cues: canonicalSigCues(cues),
			},
		}
	}
	payload := sigPayload{
		RecorderProfile: prof,
		Clips:           entries,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ClipsSignature computes the canonical signature using DefaultRecorderProfile().
func ClipsSignature(h *analyzer.Highlights) string {
	return ComputeClipsSignature(h, DefaultRecorderProfile())
}

// MasterTapeService is the unified domain service managing both local and S3 master tapes (D-05):
//   - Probe(match, steam32): coarse availability for billing quote / ETA / preview.
//   - FindReusableSnapshot(match, steam32): returns active master highlights snapshot for preview isolation.
//   - Resolve(job, workerNodeID, profile): exact signature + recorder_profile + node_id affinity decision.
//   - Commit(in): idempotent registration for both local and S3 master tapes.
//   - Evict / EvictLocalDir: synchronized DB eviction + local disk cleanup.
type MasterTapeService struct {
	store         *Store
	s3EnabledFn   func() bool
	defaultNodeID string
	nowFn         func() time.Time
}

// NewMasterTapeService constructs a MasterTapeService backed by store.
func NewMasterTapeService(store *Store, s3EnabledFn func() bool, defaultNodeID string) *MasterTapeService {
	nodeID := strings.TrimSpace(defaultNodeID)
	if nodeID == "" {
		nodeID = DefaultLocalNodeID
	}
	return &MasterTapeService{
		store:         store,
		s3EnabledFn:   s3EnabledFn,
		defaultNodeID: nodeID,
		nowFn:         time.Now,
	}
}

func (m *MasterTapeService) now() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *MasterTapeService) s3Enabled() bool {
	return m != nil && m.s3EnabledFn != nil && m.s3EnabledFn()
}

func (m *MasterTapeService) normalizeNodeID(nodeID string) string {
	n := strings.TrimSpace(nodeID)
	if n == "" {
		if m != nil && m.defaultNodeID != "" {
			return m.defaultNodeID
		}
		return DefaultLocalNodeID
	}
	return n
}

// Probe performs a coarse check of whether an active reusable master tape exists
// (either on local disk or in S3 when enabled) for billing quote, ETA, and preview.
func (m *MasterTapeService) Probe(matchID, steam32ID int64) MasterProbeResult {
	if m == nil || m.store == nil || matchID <= 0 || steam32ID <= 0 {
		return MasterProbeResult{}
	}
	now := m.now()

	// 1. Check active rows in master_tapes table (most recent first).
	tapes, err := m.store.listActiveMasterTapes(matchID, steam32ID, now)
	if err == nil {
		for _, t := range tapes {
			if t.StorageBackend == MasterBackendLocal {
				dir := t.LocalDir
				if dir == "" {
					dir = filepath.Join(m.store.ClipsDir(), masterTapeKey(matchID, steam32ID))
				}
				if hasLocalMasterDiskFiles(dir) {
					return MasterProbeResult{
						Available:       true,
						Backend:         MasterBackendLocal,
						NodeID:          t.NodeID,
						Signature:       t.ClipsHash,
						AnalysisID:      t.AnalysisID,
						AnalyzerVersion: t.AnalyzerVersion,
						HasSnapshot:     strings.TrimSpace(t.HighlightsSnapshotJSON) != "" || hasLocalHighlightsSnapshot(dir),
					}
				}
			} else if t.StorageBackend == MasterBackendS3 && m.s3Enabled() {
				return MasterProbeResult{
					Available:       true,
					Backend:         MasterBackendS3,
					NodeID:          MasterBackendS3,
					Signature:       t.ClipsHash,
					AnalysisID:      t.AnalysisID,
					AnalyzerVersion: t.AnalyzerVersion,
					HasSnapshot:     strings.TrimSpace(t.HighlightsSnapshotJSON) != "",
				}
			}
		}
	}

	// 2. Fallback: disk-only local tape (e.g. written directly on shared volume before commit).
	dir := filepath.Join(m.store.ClipsDir(), masterTapeKey(matchID, steam32ID))
	if hasLocalMasterDiskFiles(dir) {
		return MasterProbeResult{
			Available:   true,
			Backend:     MasterBackendLocal,
			NodeID:      m.defaultNodeID,
			HasSnapshot: hasLocalHighlightsSnapshot(dir),
		}
	}
	return MasterProbeResult{}
}

// FindReusableSnapshot returns the highlights snapshot associated with an active master tape
// so Preview (with force=false) can isolate users from analyzer-upgrade signature drift.
func (m *MasterTapeService) FindReusableSnapshot(matchID, steam32ID int64) (h *analyzer.Highlights, analysisID, analyzerVersion string, ok bool) {
	if m == nil || m.store == nil || matchID <= 0 || steam32ID <= 0 {
		return nil, "", "", false
	}
	now := m.now()
	tapes, err := m.store.listActiveMasterTapes(matchID, steam32ID, now)
	if err == nil {
		for _, t := range tapes {
			if t.StorageBackend == MasterBackendLocal {
				dir := t.LocalDir
				if dir == "" {
					dir = filepath.Join(m.store.ClipsDir(), masterTapeKey(matchID, steam32ID))
				}
				if !hasLocalMasterDiskFiles(dir) {
					continue
				}
				if parsed := parseHighlightsSnapshot(t.HighlightsSnapshotJSON); parsed != nil {
					return parsed, t.AnalysisID, t.AnalyzerVersion, true
				}
				if parsed := readLocalHighlightsSnapshot(dir); parsed != nil {
					return parsed, t.AnalysisID, t.AnalyzerVersion, true
				}
			} else if t.StorageBackend == MasterBackendS3 && m.s3Enabled() {
				if parsed := parseHighlightsSnapshot(t.HighlightsSnapshotJSON); parsed != nil {
					return parsed, t.AnalysisID, t.AnalyzerVersion, true
				}
			}
		}
	}
	// Disk-only fallback with highlights.snapshot.json sidecar.
	dir := filepath.Join(m.store.ClipsDir(), masterTapeKey(matchID, steam32ID))
	if hasLocalMasterDiskFiles(dir) {
		if parsed := readLocalHighlightsSnapshot(dir); parsed != nil {
			return parsed, "", parsed.AnalyzerVersion, true
		}
	}
	return nil, "", "", false
}

// Resolve determines the exact master-tape action for job on a worker with workerNodeID.
// Checks signature + recorder_profile_hash + node_id affinity (local) + disk file integrity.
func (m *MasterTapeService) Resolve(job *Job, workerNodeID string, profile RecorderProfile) MasterDirective {
	prof := profile.Normalize()
	profHash := prof.Hash()
	var sig string
	if job != nil && job.Highlights != nil {
		sig = ComputeClipsSignature(job.Highlights, prof)
	}
	fallback := MasterDirective{
		Action:              MasterActionRecord,
		Signature:           sig,
		RecorderProfile:     prof,
		RecorderProfileHash: profHash,
	}
	if m == nil || m.store == nil || job == nil || job.NeedsRecord || job.MatchID <= 0 || job.Steam32ID <= 0 || sig == "" {
		return fallback
	}

	reqNode := m.normalizeNodeID(workerNodeID)
	now := m.now()

	// 1. Query active DB records matching exact (match_id, steam32_id, clips_hash, recorder_profile_hash).
	tapes, err := m.store.listActiveMasterTapes(job.MatchID, job.Steam32ID, now)
	if err == nil {
		// Prefer local match with exact node_id affinity first.
		for _, t := range tapes {
			if t.StorageBackend != MasterBackendLocal {
				continue
			}
			if t.ClipsHash != sig || t.RecorderProfileHash != profHash {
				continue
			}
			tapeNode := m.normalizeNodeID(t.NodeID)
			if tapeNode != reqNode {
				continue
			}
			dir := t.LocalDir
			if dir == "" {
				dir = filepath.Join(m.store.ClipsDir(), masterTapeKey(job.MatchID, job.Steam32ID))
			}
			if m.verifyLocalMasterDir(dir, job.Highlights, prof) {
				return MasterDirective{
					Action:              MasterActionReuseLocal,
					Signature:           sig,
					RecorderProfile:     prof,
					RecorderProfileHash: profHash,
					NodeID:              tapeNode,
					LocalDir:            dir,
				}
			}
		}
	}

	// 2. Shared-volume local disk fallback ONLY when workerNodeID matches the control-plane local node.
	if reqNode == m.defaultNodeID {
		dir := filepath.Join(m.store.ClipsDir(), masterTapeKey(job.MatchID, job.Steam32ID))
		if m.verifyLocalMasterDir(dir, job.Highlights, prof) {
			return MasterDirective{
				Action:              MasterActionReuseLocal,
				Signature:           sig,
				RecorderProfile:     prof,
				RecorderProfileHash: profHash,
				NodeID:              m.defaultNodeID,
				LocalDir:            dir,
			}
		}
	}

	// 3. Check S3 active tape when S3 sync is enabled.
	if m.s3Enabled() && err == nil {
		for _, t := range tapes {
			if t.StorageBackend != MasterBackendS3 {
				continue
			}
			if t.ClipsHash != sig || t.RecorderProfileHash != profHash {
				continue
			}
			return MasterDirective{
				Action:              MasterActionReuseS3,
				Signature:           sig,
				RecorderProfile:     prof,
				RecorderProfileHash: profHash,
				RemoteKey:           t.StoragePrefix,
				RemoteURL:           fmt.Sprintf("/api/worker/masters/%d/%d/presign-download?signature=%s", job.MatchID, job.Steam32ID, sig),
			}
		}
	}

	return fallback
}

// Commit idempotently registers a local or S3 master tape into master_tapes.
func (m *MasterTapeService) Commit(in MasterCommitInput) (*MasterTape, *MasterTape, error) {
	if m == nil || m.store == nil {
		return nil, nil, errors.New("master tape service not initialized")
	}
	if in.MatchID <= 0 || in.Steam32ID <= 0 || !masterHashRe.MatchString(strings.TrimSpace(in.ClipsHash)) {
		return nil, nil, errors.New("invalid master tape commit parameters")
	}
	backend := strings.ToLower(strings.TrimSpace(in.StorageBackend))
	if backend == "" {
		if strings.TrimSpace(in.StoragePrefix) != "" {
			backend = MasterBackendS3
		} else {
			backend = MasterBackendLocal
		}
	}
	if backend != MasterBackendLocal && backend != MasterBackendS3 {
		return nil, nil, fmt.Errorf("unsupported storage_backend %q", backend)
	}
	nodeID := strings.TrimSpace(in.NodeID)
	if backend == MasterBackendS3 {
		nodeID = MasterBackendS3
	} else if nodeID == "" {
		nodeID = m.defaultNodeID
	}

	prof := in.RecorderProfile.Normalize()
	now := in.Now
	if now.IsZero() {
		now = m.now().UTC()
	}
	ttlDays := in.TTLDays
	if ttlDays <= 0 {
		ttlDays = defaultMasterTapeTTLDays
	}
	localDir := strings.TrimSpace(in.LocalDir)
	if backend == MasterBackendLocal && localDir == "" {
		localDir = filepath.Join(m.store.ClipsDir(), masterTapeKey(in.MatchID, in.Steam32ID))
	}

	tape := MasterTape{
		TapeKey:                masterTapeKey(in.MatchID, in.Steam32ID),
		MatchID:                in.MatchID,
		Steam32ID:              in.Steam32ID,
		StorageBackend:         backend,
		NodeID:                 nodeID,
		LocalDir:               localDir,
		HUDMode:                prof.HUDMode,
		Size:                   prof.SizeString(),
		FPS:                    prof.FPS,
		RecorderProfileHash:    prof.Hash(),
		ClipsHash:              strings.TrimSpace(in.ClipsHash),
		StoragePrefix:          strings.TrimSpace(in.StoragePrefix),
		ManifestJSON:           in.ManifestJSON,
		HighlightsSnapshotJSON: strings.TrimSpace(in.HighlightsSnapshotJSON),
		AnalysisID:             strings.TrimSpace(in.AnalysisID),
		AnalyzerVersion:        strings.TrimSpace(in.AnalyzerVersion),
		Status:                 MasterStatusActive,
		TotalBytes:             in.TotalBytes,
		CreatedAt:              now,
		ExpiresAt:              now.Add(time.Duration(ttlDays) * 24 * time.Hour),
	}
	old, err := m.store.UpsertMasterTape(tape)
	if err != nil {
		return nil, nil, err
	}
	return &tape, old, nil
}

// Evict marks local master_tapes rows for (matchID, steam32ID) as evicted and removes the local clips directory.
func (m *MasterTapeService) Evict(matchID, steam32ID int64, reason string) error {
	if m == nil || m.store == nil || matchID <= 0 || steam32ID <= 0 {
		return nil
	}
	if err := m.store.MarkLocalMasterTapesEvicted(matchID, steam32ID); err != nil {
		return err
	}
	dir := filepath.Join(m.store.ClipsDir(), masterTapeKey(matchID, steam32ID))
	if err := os.RemoveAll(dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// EvictLocalDir parses a clips directory basename "{match_id}_{steam32_id}",
// marks matching local master_tapes rows as evicted in DB, and removes the path on disk.
func (m *MasterTapeService) EvictLocalDir(dirName string, isDir bool, reason string) error {
	if m == nil || m.store == nil {
		return nil
	}
	if matchID, steam32ID, ok := parseMasterTapeKey(dirName); ok {
		if err := m.store.MarkLocalMasterTapesEvicted(matchID, steam32ID); err != nil {
			return err
		}
	}
	full := filepath.Join(m.store.ClipsDir(), dirName)
	return removePath(full, isDir)
}

func parseMasterTapeKey(name string) (int64, int64, bool) {
	parts := strings.Split(strings.TrimSpace(name), "_")
	if len(parts) != 2 {
		return 0, 0, false
	}
	mID, err1 := strconv.ParseInt(parts[0], 10, 64)
	sID, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || mID <= 0 || sID <= 0 {
		return 0, 0, false
	}
	return mID, sID, true
}

func hasLocalMasterDiskFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == "master.json" || name == "timeline.json" || strings.HasSuffix(name, ".mp4") {
			if info, serr := e.Info(); serr == nil && info.Size() > 0 {
				return true
			}
		}
	}
	return false
}

func hasLocalHighlightsSnapshot(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "highlights.snapshot.json"))
	return err == nil && !info.IsDir() && info.Size() > 0
}

func readLocalHighlightsSnapshot(dir string) *analyzer.Highlights {
	raw, err := os.ReadFile(filepath.Join(dir, "highlights.snapshot.json"))
	if err != nil || len(raw) == 0 {
		return nil
	}
	return parseHighlightsSnapshot(string(raw))
}

func parseHighlightsSnapshot(raw string) *analyzer.Highlights {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var h analyzer.Highlights
	if err := json.Unmarshal([]byte(trimmed), &h); err != nil {
		return nil
	}
	if len(h.Clips) == 0 {
		return nil
	}
	analyzer.NormalizeHighlightsCameras(&h)
	return &h
}

type localMasterManifestV2 struct {
	SchemaVersion       int              `json:"schema_version"`
	Signature           string           `json:"signature"`
	RecorderProfile     *RecorderProfile `json:"recorder_profile"`
	RecorderProfileHash string           `json:"recorder_profile_hash"`
	HUDMode             string           `json:"hud_mode"`
	Size                string           `json:"size"`
	FPS                 int              `json:"fps"`
	Clips               []struct {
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

// verifyLocalMasterDir strictly verifies both recorder_profile (hud_mode/size/fps) AND
// clips (start_tick, end_tick, camera, and non-empty MP4 files on disk).
// Supports both v2 master.json and legacy timeline.json manifests cleanly.
func (m *MasterTapeService) verifyLocalMasterDir(dir string, h *analyzer.Highlights, wantProfile RecorderProfile) bool {
	if h == nil || len(h.Clips) == 0 {
		return false
	}
	prof := wantProfile.Normalize()
	var raw []byte
	var err error
	raw, err = os.ReadFile(filepath.Join(dir, "master.json"))
	if err != nil {
		raw, err = os.ReadFile(filepath.Join(dir, "timeline.json"))
		if err != nil {
			return false
		}
	}
	var mf localMasterManifestV2
	if err := json.Unmarshal(raw, &mf); err != nil {
		return false
	}
	if (mf.SchemaVersion != 1 && mf.SchemaVersion != 2) || len(mf.Clips) != len(h.Clips) {
		return false
	}

	// Strictly verify recorder_profile (fixes Go-vs-Python hud_mode/size/fps mismatch bug!).
	var gotProf RecorderProfile
	if mf.RecorderProfile != nil {
		gotProf = mf.RecorderProfile.Normalize()
	} else {
		if strings.TrimSpace(mf.HUDMode) == "" || strings.TrimSpace(mf.Size) == "" || mf.FPS <= 0 {
			return false
		}
		w, ht, ok := parseSizeString(mf.Size)
		if !ok {
			return false
		}
		gotProf = RecorderProfile{
			Width:   w,
			Height:  ht,
			FPS:     mf.FPS,
			HUDMode: mf.HUDMode,
		}.Normalize()
	}
	if gotProf.Hash() != prof.Hash() {
		return false
	}

	// Verify each clip's ticks, camera, and non-empty MP4 file (NO positional clip.id check!).
	for i, want := range h.Clips {
		got := mf.Clips[i]
		if got.StartTick != want.StartTick || got.EndTick != want.EndTick {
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

// BackfillMasterTapeAnalysisID populates master_tapes.analysis_id when empty so
// subsequent preview / re-render calls resolve the exact same analysis_id without duplicating rows.
func (s *Store) BackfillMasterTapeAnalysisID(matchID, steam32ID int64, clipsHash, analysisID string) error {
	if s == nil || s.db == nil || matchID <= 0 || steam32ID <= 0 || strings.TrimSpace(analysisID) == "" {
		return nil
	}
	if sig := strings.TrimSpace(clipsHash); sig != "" {
		_, err := s.db.Exec(
			`UPDATE master_tapes SET analysis_id = ? WHERE match_id = ? AND steam32_id = ? AND clips_hash = ? AND status = ? AND analysis_id = ''`,
			strings.TrimSpace(analysisID), matchID, steam32ID, sig, MasterStatusActive,
		)
		return err
	}
	_, err := s.db.Exec(
		`UPDATE master_tapes SET analysis_id = ? WHERE match_id = ? AND steam32_id = ? AND status = ? AND analysis_id = ''`,
		strings.TrimSpace(analysisID), matchID, steam32ID, MasterStatusActive,
	)
	return err
}

// MarkLocalMasterTapesEvicted marks all active local master_tapes rows for (matchID, steam32ID) as evicted.
func (s *Store) MarkLocalMasterTapesEvicted(matchID, steam32ID int64) error {
	if s == nil || s.db == nil || matchID <= 0 || steam32ID <= 0 {
		return nil
	}
	_, err := s.db.Exec(
		`UPDATE master_tapes SET status = ? WHERE match_id = ? AND steam32_id = ? AND storage_backend = ? AND status = ?`,
		MasterStatusEvicted, matchID, steam32ID, MasterBackendLocal, MasterStatusActive,
	)
	return err
}

func (s *Store) listActiveMasterTapes(matchID, steam32ID int64, now time.Time) ([]MasterTape, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	rows, err := s.db.Query(`
		SELECT tape_key, match_id, steam32_id, storage_backend, node_id, local_dir,
		       hud_mode, size, fps, recorder_profile_hash, clips_hash, storage_prefix,
		       manifest_json, highlights_snapshot_json, analysis_id, analyzer_version,
		       status, total_bytes, created_at, expires_at
		FROM master_tapes
		WHERE match_id = ? AND steam32_id = ? AND status = ? AND expires_at > ?
		ORDER BY created_at DESC, id DESC
	`, matchID, steam32ID, MasterStatusActive, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MasterTape
	for rows.Next() {
		t, serr := scanMasterTape(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// DefaultMasterTapeService returns a local-only MasterTapeService bound to Store.
func (s *Store) DefaultMasterTapeService() *MasterTapeService {
	return NewMasterTapeService(s, nil, DefaultLocalNodeID)
}

// EvictLocalMasterDir delegates local clips directory eviction to MasterTapeService.
func (s *Store) EvictLocalMasterDir(dirName string, isDir bool, reason string) error {
	return s.DefaultMasterTapeService().EvictLocalDir(dirName, isDir, reason)
}

// WorkerNodeIDFromEnv returns the configured local node/volume ID (default "local").
func WorkerNodeIDFromEnv() string {
	if v := strings.TrimSpace(os.Getenv("MASTER_NODE_ID")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("WORKER_NODE_ID")); v != "" {
		return v
	}
	return DefaultLocalNodeID
}
