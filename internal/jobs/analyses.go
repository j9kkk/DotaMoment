package jobs

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

const (
	AnalysisSourcePreview = "preview"
	AnalysisSourceJob     = "job"
	AnalysisSourceMaster  = "master"
	AnalysisSourceCustom  = "custom"

	defaultAnalysisTTLDays = 14
)

// Analysis represents an immutable highlight analysis snapshot persisted in the
// analyses table (D-05). Multiple jobs (e.g. template re-renders) can reference
// the same Analysis without re-running analyzer or invalidating master tapes.
type Analysis struct {
	ID               string               `json:"analysis_id"`
	MatchID          int64                `json:"match_id"`
	Steam32ID        int64                `json:"steam32_id"`
	Source           string               `json:"source"`
	AnalyzerVersion  string               `json:"analyzer_version"`
	ClipsSignature   string               `json:"clips_signature"`
	Highlights       *analyzer.Highlights `json:"highlights"`
	MatchDurationSec float64              `json:"match_duration_sec"`
	ReplayPath       string               `json:"replay_path,omitempty"`
	CreatedAt        time.Time            `json:"created_at"`
	ExpiresAt        *time.Time           `json:"expires_at,omitempty"`
}

func newAnalysisID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "an_" + hex.EncodeToString(b[:]), nil
}

// CreateAnalysis persists an immutable analysis snapshot in SQLite and returns it.
func (s *Store) CreateAnalysis(in Analysis) (*Analysis, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("jobs: store not initialized")
	}
	if in.MatchID <= 0 || in.Steam32ID <= 0 || in.Highlights == nil {
		return nil, errors.New("jobs: invalid analysis input")
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		var err error
		id, err = newAnalysisID()
		if err != nil {
			return nil, fmt.Errorf("generate analysis id: %w", err)
		}
	}
	norm := normalizeHighlightsCopy(in.Highlights)
	if norm.MatchID == 0 {
		norm.MatchID = in.MatchID
	}
	if norm.Steam32ID == 0 {
		norm.Steam32ID = in.Steam32ID
	}
	ver := strings.TrimSpace(in.AnalyzerVersion)
	if ver == "" {
		ver = strings.TrimSpace(norm.AnalyzerVersion)
	}
	if ver == "" {
		ver = analyzer.AnalyzerVersion()
	}
	norm.AnalyzerVersion = ver

	sig := strings.TrimSpace(in.ClipsSignature)
	if sig == "" {
		sig = ComputeClipsSignature(norm, DefaultRecorderProfile())
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = AnalysisSourceJob
	}
	dur := in.MatchDurationSec
	if dur <= 0 {
		dur = norm.MatchDurationSec
	}
	now := in.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var expUnix int64
	var expPtr *time.Time
	if in.ExpiresAt != nil && !in.ExpiresAt.IsZero() {
		t := in.ExpiresAt.UTC()
		expUnix = t.Unix()
		expPtr = &t
	} else {
		t := now.Add(defaultAnalysisTTLDays * 24 * time.Hour)
		expUnix = t.Unix()
		expPtr = &t
	}

	raw, err := json.Marshal(norm)
	if err != nil {
		return nil, fmt.Errorf("marshal analysis highlights: %w", err)
	}

	_, err = s.db.Exec(`
		INSERT INTO analyses (id, match_id, steam32_id, source, analyzer_version, clips_signature, highlights_json, match_duration_sec, replay_path, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			source = excluded.source,
			analyzer_version = excluded.analyzer_version,
			clips_signature = excluded.clips_signature,
			highlights_json = excluded.highlights_json,
			match_duration_sec = excluded.match_duration_sec,
			replay_path = excluded.replay_path,
			expires_at = excluded.expires_at
	`, id, in.MatchID, in.Steam32ID, source, ver, sig, string(raw), dur, strings.TrimSpace(in.ReplayPath), now.Unix(), expUnix)
	if err != nil {
		return nil, err
	}
	return &Analysis{
		ID:               id,
		MatchID:          in.MatchID,
		Steam32ID:        in.Steam32ID,
		Source:           source,
		AnalyzerVersion:  ver,
		ClipsSignature:   sig,
		Highlights:       norm,
		MatchDurationSec: dur,
		ReplayPath:       strings.TrimSpace(in.ReplayPath),
		CreatedAt:        now.UTC(),
		ExpiresAt:        expPtr,
	}, nil
}

// GetAnalysis fetches an analysis record by ID.
func (s *Store) GetAnalysis(id string) (*Analysis, error) {
	if s == nil || s.db == nil || strings.TrimSpace(id) == "" {
		return nil, ErrNotFound
	}
	row := s.db.QueryRow(`
		SELECT id, match_id, steam32_id, source, analyzer_version, clips_signature, highlights_json, match_duration_sec, replay_path, created_at, expires_at
		FROM analyses WHERE id = ?
	`, strings.TrimSpace(id))
	a, err := scanAnalysis(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// FindAnalysisBySignature looks up an existing analysis matching (match_id, steam32_id, clips_signature)
// using idx_analyses_signature so repeated preview/rerender calls reuse the exact same analysis_id idempotently.
func (s *Store) FindAnalysisBySignature(matchID, steam32ID int64, clipsSignature string) (*Analysis, error) {
	if s == nil || s.db == nil || matchID <= 0 || steam32ID <= 0 || strings.TrimSpace(clipsSignature) == "" {
		return nil, nil
	}
	row := s.db.QueryRow(`
		SELECT id, match_id, steam32_id, source, analyzer_version, clips_signature, highlights_json, match_duration_sec, replay_path, created_at, expires_at
		FROM analyses
		WHERE match_id = ? AND steam32_id = ? AND clips_signature = ?
		ORDER BY created_at DESC, rowid DESC
		LIMIT 1
	`, matchID, steam32ID, strings.TrimSpace(clipsSignature))
	a, err := scanAnalysis(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// EnsureAnalysisForSnapshot idempotently returns an existing analysis with the same clips_signature
// for (match_id, steam32_id), or creates a new one if none exists yet.
func (s *Store) EnsureAnalysisForSnapshot(matchID, steam32ID int64, h *analyzer.Highlights, source, analyzerVersion, replayPath string, now time.Time) (*Analysis, error) {
	if s == nil || s.db == nil || matchID <= 0 || steam32ID <= 0 || h == nil {
		return nil, errors.New("jobs: invalid analysis snapshot input")
	}
	norm := normalizeHighlightsCopy(h)
	sig := ComputeClipsSignature(norm, DefaultRecorderProfile())
	if sig != "" {
		if existing, err := s.FindAnalysisBySignature(matchID, steam32ID, sig); err == nil && existing != nil {
			return existing, nil
		}
	}
	return s.CreateAnalysis(Analysis{
		MatchID:          matchID,
		Steam32ID:        steam32ID,
		Source:           source,
		AnalyzerVersion:  analyzerVersion,
		ClipsSignature:   sig,
		Highlights:       norm,
		MatchDurationSec: norm.MatchDurationSec,
		ReplayPath:       replayPath,
		CreatedAt:        now,
	})
}

// LatestAnalysis returns the most recent non-expired non-custom analysis for (match_id, steam32_id).
func (s *Store) LatestAnalysis(matchID, steam32ID int64, now time.Time) (*Analysis, error) {
	if s == nil || s.db == nil || matchID <= 0 || steam32ID <= 0 {
		return nil, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	row := s.db.QueryRow(`
		SELECT id, match_id, steam32_id, source, analyzer_version, clips_signature, highlights_json, match_duration_sec, replay_path, created_at, expires_at
		FROM analyses
		WHERE match_id = ? AND steam32_id = ? AND source != ? AND (expires_at = 0 OR expires_at > ?)
		ORDER BY created_at DESC, rowid DESC
		LIMIT 1
	`, matchID, steam32ID, AnalysisSourceCustom, now.Unix())
	a, err := scanAnalysis(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// PruneExpiredAnalyses deletes expired analyses that are no longer referenced by active jobs or active master tapes.
func (s *Store) PruneExpiredAnalyses(now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	res, err := s.db.Exec(`
		DELETE FROM analyses
		WHERE expires_at > 0 AND expires_at <= ?
		  AND id NOT IN (SELECT DISTINCT analysis_id FROM jobs WHERE analysis_id != '' AND status IN (?, ?, ?))
		  AND id NOT IN (SELECT DISTINCT analysis_id FROM master_tapes WHERE analysis_id != '' AND status = ?)
	`, now.Unix(), StatusAnalyzing, StatusReadyToRender, StatusRendering, MasterStatusActive)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanAnalysis(sc interface{ Scan(...any) error }) (*Analysis, error) {
	var (
		a          Analysis
		raw        string
		createdSec int64
		expiresSec int64
	)
	if err := sc.Scan(
		&a.ID, &a.MatchID, &a.Steam32ID, &a.Source, &a.AnalyzerVersion,
		&a.ClipsSignature, &raw, &a.MatchDurationSec, &a.ReplayPath,
		&createdSec, &expiresSec,
	); err != nil {
		return nil, err
	}
	var h analyzer.Highlights
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		return nil, fmt.Errorf("unmarshal analyses.highlights_json: %w", err)
	}
	analyzer.NormalizeHighlightsCameras(&h)
	a.Highlights = &h
	a.CreatedAt = time.Unix(createdSec, 0).UTC()
	if expiresSec > 0 {
		t := time.Unix(expiresSec, 0).UTC()
		a.ExpiresAt = &t
	}
	return &a, nil
}
