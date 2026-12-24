package creator

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openCreatorTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "creator_test.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type stubIdentity struct {
	caller CallerInfo
}

func (s stubIdentity) Caller(*http.Request) CallerInfo {
	return s.caller
}

type stubEntitlement struct {
	subs map[string]bool
	err  error
}

func (s stubEntitlement) HasCreatorSubscription(userID string) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	return s.subs[userID], nil
}

type stubModerator struct {
	blockedWords []string
	calls        int
	lastOpenID   string
}

func (s *stubModerator) CheckText(_ context.Context, text, mpOpenID string) (bool, string) {
	s.calls++
	s.lastOpenID = mpOpenID
	for _, w := range s.blockedWords {
		if strings.Contains(text, w) {
			return false, "自定义角标包含违规词"
		}
	}
	return true, ""
}

type stubJobLookup struct {
	readJobs  map[string]*JobSnapshot
	ownerJobs map[string]*JobSnapshot
	readErr   error
	ownerErr  error
}

func (s *stubJobLookup) GetJobForRead(_ *http.Request, jobID string) (*JobSnapshot, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	j, ok := s.readJobs[jobID]
	if !ok {
		return nil, ErrJobNotFound
	}
	return j, nil
}

func (s *stubJobLookup) GetJobForOwner(_ *http.Request, jobID string) (*JobSnapshot, error) {
	if s.ownerErr != nil {
		return nil, s.ownerErr
	}
	j, ok := s.ownerJobs[jobID]
	if !ok {
		return nil, ErrJobNotFound
	}
	return j, nil
}

func boolPtr(v bool) *bool { return &v }

func TestPresetsCRUDLimitDefaultExclusionAndModeration(t *testing.T) {
	db := openCreatorTestDB(t)
	store, err := NewPresetStore(db)
	if err != nil {
		t.Fatalf("NewPresetStore: %v", err)
	}
	now := time.Date(2026, 12, 20, 4, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })

	mod := &stubModerator{blockedWords: []string{"违禁词"}}
	curCaller := CallerInfo{UserID: "u_creator1", Role: "user", MPOpenID: "mp_open_1", Authenticated: true}
	h := NewHandlers(HandlerDeps{
		Presets:   store,
		Identity:  identityFunc(func(*http.Request) CallerInfo { return curCaller }),
		Moderator: mod,
		Config:    Config{AuthEnabled: true},
	})
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. Unauthenticated under AUTH_ENABLED=1 -> 401
	curCaller = CallerInfo{}
	rec401 := httptest.NewRecorder()
	mux.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/api/me/presets", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth presets list, got %d", rec401.Code)
	}

	// 2. Authenticated create preset #1 (default=true)
	curCaller = CallerInfo{UserID: "u_creator1", Role: "user", MPOpenID: "mp_open_1", Authenticated: true}
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, httptest.NewRequest(
		http.MethodPost,
		"/api/me/presets",
		strings.NewReader(`{"name":"B站+抖音双出","template_ids":["esports-clean-16x9","douyin-headline-9x16"],"quality":"high","bgm":"edm","watermark":false,"custom_tag":"抖音@刀塔老哥","is_default":true}`),
	))
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating preset 1, got %d body=%s", rec1.Code, rec1.Body.String())
	}
	var p1 CreatorPreset
	if err := json.Unmarshal(rec1.Body.Bytes(), &p1); err != nil {
		t.Fatalf("unmarshal p1: %v", err)
	}
	if !strings.HasPrefix(p1.PresetID, "pr_") || p1.UserID != "u_creator1" || !p1.IsDefault || p1.Watermark == nil || *p1.Watermark {
		t.Fatalf("unexpected preset 1: %+v", p1)
	}
	if mod.calls != 1 || mod.lastOpenID != "mp_open_1" {
		t.Fatalf("expected moderator invoked with mp_open_1, got calls=%d openid=%q", mod.calls, mod.lastOpenID)
	}

	// 3. Blocked custom_tag -> 400 CONTENT_UNSAFE
	recUnsafe := httptest.NewRecorder()
	mux.ServeHTTP(recUnsafe, httptest.NewRequest(
		http.MethodPost,
		"/api/me/presets",
		strings.NewReader(`{"name":"违规预设","template_ids":["esports-clean-16x9"],"custom_tag":"含违禁词角标"}`),
	))
	if recUnsafe.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 CONTENT_UNSAFE, got %d body=%s", recUnsafe.Code, recUnsafe.Body.String())
	}
	var errResp apiError
	_ = json.Unmarshal(recUnsafe.Body.Bytes(), &errResp)
	if errResp.Code != CodeContentUnsafe {
		t.Fatalf("expected code=%s, got %q", CodeContentUnsafe, errResp.Code)
	}

	// 4. Duplicate template_ids -> 400 BAD_REQUEST
	recDup := httptest.NewRecorder()
	mux.ServeHTTP(recDup, httptest.NewRequest(
		http.MethodPost,
		"/api/me/presets",
		strings.NewReader(`{"name":"重复模板","template_ids":["esports-clean-16x9","esports-clean-16x9"]}`),
	))
	if recDup.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on duplicate template_ids, got %d", recDup.Code)
	}

	// 5. Create preset #2 with is_default=true -> mutual exclusion clears p1.is_default
	now = now.Add(time.Minute)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(
		http.MethodPost,
		"/api/me/presets",
		strings.NewReader(`{"name":"新默认预设","template_ids":["douyin-headline-9x16"],"is_default":true}`),
	))
	if rec2.Code != http.StatusCreated {
		t.Fatalf("expected 201 preset 2, got %d body=%s", rec2.Code, rec2.Body.String())
	}
	var p2 CreatorPreset
	_ = json.Unmarshal(rec2.Body.Bytes(), &p2)

	recList := httptest.NewRecorder()
	mux.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/api/me/presets", nil))
	if recList.Code != http.StatusOK {
		t.Fatalf("list presets status=%d", recList.Code)
	}
	var listResp struct {
		Items      []CreatorPreset `json:"items"`
		MaxPresets int             `json:"max_presets"`
	}
	_ = json.Unmarshal(recList.Body.Bytes(), &listResp)
	if listResp.MaxPresets != MaxPresetsPerUser || len(listResp.Items) != 2 {
		t.Fatalf("unexpected listResp: %+v", listResp)
	}
	if listResp.Items[0].PresetID != p2.PresetID || !listResp.Items[0].IsDefault || listResp.Items[1].IsDefault {
		t.Fatalf("expected default mutual exclusion (p2 default, p1 non-default), got %+v", listResp.Items)
	}

	// 6. Fill up to 10 presets; 11th must fail with 409 PRESET_LIMIT_EXCEEDED
	for i := 3; i <= MaxPresetsPerUser; i++ {
		now = now.Add(time.Second)
		rec := httptest.NewRecorder()
		body := fmt.Sprintf(`{"name":"预设-%d","template_ids":["esports-clean-16x9"]}`, i)
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/me/presets", strings.NewReader(body)))
		if rec.Code != http.StatusCreated {
			t.Fatalf("preset #%d create failed: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	rec11 := httptest.NewRecorder()
	mux.ServeHTTP(rec11, httptest.NewRequest(
		http.MethodPost,
		"/api/me/presets",
		strings.NewReader(`{"name":"超出上限","template_ids":["esports-clean-16x9"]}`),
	))
	if rec11.Code != http.StatusConflict {
		t.Fatalf("expected 409 PRESET_LIMIT_EXCEEDED on 11th preset, got %d body=%s", rec11.Code, rec11.Body.String())
	}
	errResp = apiError{}
	_ = json.Unmarshal(rec11.Body.Bytes(), &errResp)
	if errResp.Code != CodePresetLimitExceeded {
		t.Fatalf("expected code=%s, got %q", CodePresetLimitExceeded, errResp.Code)
	}

	// 7. Cross-user delete -> 403 FORBIDDEN
	curCaller = CallerInfo{UserID: "u_other", Role: "user", Authenticated: true}
	recDel403 := httptest.NewRecorder()
	mux.ServeHTTP(recDel403, httptest.NewRequest(http.MethodDelete, "/api/me/presets/"+p1.PresetID, nil))
	if recDel403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 deleting other user's preset, got %d", recDel403.Code)
	}

	// 8. Owner delete -> 200 OK; second delete -> 404 NOT_FOUND
	curCaller = CallerInfo{UserID: "u_creator1", Role: "user", Authenticated: true}
	recDel200 := httptest.NewRecorder()
	mux.ServeHTTP(recDel200, httptest.NewRequest(http.MethodDelete, "/api/me/presets/"+p1.PresetID, nil))
	if recDel200.Code != http.StatusOK {
		t.Fatalf("expected 200 owner delete, got %d body=%s", recDel200.Code, recDel200.Body.String())
	}
	recDel404 := httptest.NewRecorder()
	mux.ServeHTTP(recDel404, httptest.NewRequest(http.MethodDelete, "/api/me/presets/"+p1.PresetID, nil))
	if recDel404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting already deleted preset, got %d", recDel404.Code)
	}
}

func TestPresetsAuthDisabledFallsBackToLocalDefault(t *testing.T) {
	db := openCreatorTestDB(t)
	store, err := NewPresetStore(db)
	if err != nil {
		t.Fatalf("NewPresetStore: %v", err)
	}
	h := NewHandlers(HandlerDeps{
		Presets: store,
		Config:  Config{AuthEnabled: false},
	})
	mux := http.NewServeMux()
	h.Register(mux)

	recPost := httptest.NewRecorder()
	mux.ServeHTTP(recPost, httptest.NewRequest(
		http.MethodPost,
		"/api/me/presets",
		strings.NewReader(`{"name":"本地默认配置","template_ids":["esports-clean-16x9"]}`),
	))
	if recPost.Code != http.StatusCreated {
		t.Fatalf("expected 201 under AUTH_ENABLED=0, got %d body=%s", recPost.Code, recPost.Body.String())
	}
	var created CreatorPreset
	_ = json.Unmarshal(recPost.Body.Bytes(), &created)
	if created.UserID != DefaultLocalOwnerID {
		t.Fatalf("expected user_id=%q, got %q", DefaultLocalOwnerID, created.UserID)
	}

	recGet := httptest.NewRecorder()
	mux.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/me/presets", nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("expected 200 list under AUTH_ENABLED=0, got %d", recGet.Code)
	}
	var listResp struct {
		Items []CreatorPreset `json:"items"`
	}
	_ = json.Unmarshal(recGet.Body.Bytes(), &listResp)
	if len(listResp.Items) != 1 || listResp.Items[0].PresetID != created.PresetID {
		t.Fatalf("unexpected local presets list: %+v", listResp.Items)
	}
}

func TestCopywriterAll12ClipTypesAndPublishKit(t *testing.T) {
	cases := map[string]string{
		"rampage":            "五杀暴走",
		"ultra_kill":         "四杀狂飙",
		"triple_kill":        "三杀收割",
		"double_kill":        "双杀斩获",
		"aegis_snatch":       "极限抢盾",
		"godlike":            "超越神杀",
		"teamfight":          "高能团战",
		"solo_kill":          "精准单杀",
		"buyback_turnaround": "买活反杀",
		"roshan_wipe":        "肉山团灭",
		"clutch_kill":        "残血反杀",
		"skillshot_kill":     "预判狙杀",
		"big_ultimate":       "完美团控",
		"clutch_save":        "极限救人",
		"solo_outplay":       "以少打多",
		"burst_delete":       "瞬间秒杀",
		"skirmish":           "连续收割",
		"custom":             "自定义高光",
		"BUYBACK TURNAROUND": "买活反杀",
		"ROSHAN WIPE":        "肉山团灭",
		"CLUTCH KILL":        "残血反杀",
		"SKILLSHOT KILL":     "预判狙杀",
		"BIG ULTIMATE":       "完美团控",
		"CLUTCH SAVE":        "极限救人",
		"SOLO OUTPLAY":       "以少打多",
		"BURST DELETE":       "瞬间秒杀",
		"SKIRMISH":           "连续收割",
		"CUSTOM CLIP":        "自定义高光",
	}
	for raw, want := range cases {
		if got := ClipLabelCN(raw); got != want {
			t.Errorf("ClipLabelCN(%q) = %q, want %q", raw, got, want)
		}
	}

	job := &JobSnapshot{
		JobID:      "job_kit_01",
		UserID:     "u_owner",
		MatchID:    8123456789,
		Steam32ID:  123456789,
		TemplateID: "esports-clean-16x9",
		Aspect:     "16:9",
		Status:     "done",
		HeroName:   "npc_dota_hero_nevermore",
		HeroCN:     "影魔",
		Kills:      18,
		Deaths:     2,
		Assists:    9,
		Win:        boolPtr(true),
		CustomTag:  "抖音@刀塔老哥",
		CoverURL:   "/api/jobs/job_kit_01/cover",
		PosterURL:  "/api/jobs/job_kit_01/poster",
		ShareURL:   "https://dotamoment.example.com/share/job_kit_01?t=abc",
		Clips: []ClipSnapshot{
			{ID: "clip-1", Type: "clutch_kill", Label: "CLUTCH KILL", StartSec: 612, EndSec: 625, Score: 55},
			{ID: "clip-2", Type: "roshan_wipe", Label: "ROSHAN WIPE", StartSec: 1205, EndSec: 1242, Score: 70},
			{ID: "clip-3", Type: "buyback_turnaround", Label: "BUYBACK TURNAROUND", StartSec: 1830, EndSec: 1865, Score: 65},
		},
	}

	kit := BuildPublishKit(job, true)
	if kit.HeroCN != "影魔" || kit.KDA != "18/2/9" || kit.TopHighlightCN != "肉山团灭" {
		t.Fatalf("unexpected kit summary: %+v", kit)
	}
	if !kit.JianyingEligible || kit.JianyingDraftURL != "/api/jobs/job_kit_01/jianying-draft" {
		t.Fatalf("unexpected kit draft fields: %+v", kit)
	}

	// Douyin checks
	if kit.Platforms.Douyin.Platform != "douyin" || len(kit.Platforms.Douyin.Hashtags) < 6 {
		t.Fatalf("unexpected douyin copy: %+v", kit.Platforms.Douyin)
	}
	if !strings.Contains(kit.Platforms.Douyin.Title, "影魔") || !strings.Contains(kit.Platforms.Douyin.Title, "肉山团灭") {
		t.Fatalf("douyin title missing hero/top highlight: %q", kit.Platforms.Douyin.Title)
	}
	if len([]rune(kit.Platforms.Douyin.Title)) > 30 {
		t.Fatalf("douyin title exceeds 30 runes: %q", kit.Platforms.Douyin.Title)
	}

	// Bilibili checks (timeline with MM:SS for all 3 clips)
	bili := kit.Platforms.Bilibili
	if bili.Platform != "bilibili" || !strings.Contains(bili.Description, "10:12 残血反杀") ||
		!strings.Contains(bili.Description, "20:05 肉山团灭") ||
		!strings.Contains(bili.Description, "30:30 买活反杀") {
		t.Fatalf("bilibili description missing timeline entries: %s", bili.Description)
	}
	if len([]rune(bili.Title)) > 50 {
		t.Fatalf("bilibili title exceeds 50 runes: %q", bili.Title)
	}

	// WeChat checks
	wc := kit.Platforms.WeChat
	if wc.Platform != "wechat" || !strings.Contains(wc.Description, job.ShareURL) || !strings.Contains(wc.Description, job.CustomTag) {
		t.Fatalf("wechat copy missing share url or custom tag: %+v", wc)
	}
}

func TestPublishKitShareVisitorJianyingEligibleFalseEvenWithSub(t *testing.T) {
	shareJob := &JobSnapshot{
		JobID:          "job_shared",
		UserID:         "u_owner",
		IsShareVisitor: true,
		MatchID:        777,
		Status:         "done",
		HeroCN:         "祈求者",
		Kills:          14,
		Deaths:         3,
		Assists:        11,
		Clips:          []ClipSnapshot{{ID: "clip-1", Type: "rampage", StartSec: 300, EndSec: 325, Score: 100}},
	}
	ownerJob := *shareJob
	ownerJob.IsShareVisitor = false

	lookup := &stubJobLookup{
		readJobs: map[string]*JobSnapshot{
			"job_shared": shareJob,
			"job_owned":  &ownerJob,
			"job_wip": {
				JobID:  "job_wip",
				UserID: "u_sub_visitor",
				Status: "rendering",
			},
		},
	}

	h := NewHandlers(HandlerDeps{
		Jobs:        lookup,
		Identity:    stubIdentity{caller: CallerInfo{UserID: "u_sub_visitor", Role: "user", Authenticated: true}},
		Entitlement: stubEntitlement{subs: map[string]bool{"u_sub_visitor": true, "u_owner": true}},
		Config:      Config{AuthEnabled: true},
	})
	mux := http.NewServeMux()
	h.Register(mux)

	// Share visitor who has an active subscription MUST still get jianying_eligible: false!
	recShare := httptest.NewRecorder()
	mux.ServeHTTP(recShare, httptest.NewRequest(http.MethodGet, "/api/jobs/job_shared/publish-kit?share_token=tok", nil))
	if recShare.Code != http.StatusOK {
		t.Fatalf("expected 200 share publish-kit, got %d body=%s", recShare.Code, recShare.Body.String())
	}
	var kitShare PublishKitResponse
	_ = json.Unmarshal(recShare.Body.Bytes(), &kitShare)
	if kitShare.JianyingEligible {
		t.Fatalf("expected jianying_eligible=false for share visitor even with active subscription")
	}

	// Non-done job -> 409 JOB_NOT_DONE
	recWIP := httptest.NewRecorder()
	mux.ServeHTTP(recWIP, httptest.NewRequest(http.MethodGet, "/api/jobs/job_wip/publish-kit", nil))
	if recWIP.Code != http.StatusConflict {
		t.Fatalf("expected 409 JOB_NOT_DONE, got %d", recWIP.Code)
	}
	var errResp apiError
	_ = json.Unmarshal(recWIP.Body.Bytes(), &errResp)
	if errResp.Code != CodeJobNotDone {
		t.Fatalf("expected code=%s, got %q", CodeJobNotDone, errResp.Code)
	}

	// Owner with subscription -> jianying_eligible: true
	hOwner := NewHandlers(HandlerDeps{
		Jobs:        lookup,
		Identity:    stubIdentity{caller: CallerInfo{UserID: "u_owner", Role: "user", Authenticated: true}},
		Entitlement: stubEntitlement{subs: map[string]bool{"u_owner": true}},
		Config:      Config{AuthEnabled: true},
	})
	muxOwner := http.NewServeMux()
	hOwner.Register(muxOwner)
	recOwner := httptest.NewRecorder()
	muxOwner.ServeHTTP(recOwner, httptest.NewRequest(http.MethodGet, "/api/jobs/job_owned/publish-kit", nil))
	var kitOwner PublishKitResponse
	_ = json.Unmarshal(recOwner.Body.Bytes(), &kitOwner)
	if !kitOwner.JianyingEligible {
		t.Fatalf("expected jianying_eligible=true for subscribed owner")
	}
}

func TestJianyingDraftExportZipValidationAndEntitlement(t *testing.T) {
	clipsDir := t.TempDir()
	clip1Data := bytes.Repeat([]byte("MP4-CLIP-ONE-PAYLOAD-"), 512)
	clip2Data := bytes.Repeat([]byte("MP4-CLIP-TWO-PAYLOAD-"), 512)
	if err := os.WriteFile(filepath.Join(clipsDir, "clip-01.mp4"), clip1Data, 0o600); err != nil {
		t.Fatalf("write clip-01.mp4: %v", err)
	}
	if err := os.WriteFile(filepath.Join(clipsDir, "clip-02.mp4"), clip2Data, 0o600); err != nil {
		t.Fatalf("write clip-02.mp4: %v", err)
	}
	// Ignored non-matching file & subdirectory (security guard)
	if err := os.WriteFile(filepath.Join(clipsDir, "secret.txt"), []byte("do-not-include"), 0o600); err != nil {
		t.Fatalf("write secret.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(clipsDir, "clip-1.mp4"), []byte("bad-pattern"), 0o600); err != nil {
		t.Fatalf("write clip-1.mp4: %v", err)
	}

	doneJob := &JobSnapshot{
		JobID:      "7f9a1b2c3d4e5f60",
		UserID:     "u_creator",
		MatchID:    8123456789,
		Steam32ID:  123456789,
		TemplateID: "douyin-headline-9x16",
		Aspect:     "9:16",
		Status:     "done",
		HeroCN:     "影魔",
		Kills:      18,
		Deaths:     2,
		Assists:    9,
		Clips: []ClipSnapshot{
			{ID: "clip-1", Type: "buyback_turnaround", StartSec: 1205, EndSec: 1241.5, Score: 65},
			{ID: "clip-2", Type: "roshan_wipe", StartSec: 1600, EndSec: 1620, Score: 70},
		},
		ClipsDir: clipsDir,
	}
	wipJob := *doneJob
	wipJob.JobID = "job_rendering"
	wipJob.Status = "rendering"

	lookup := &stubJobLookup{
		ownerJobs: map[string]*JobSnapshot{
			doneJob.JobID: doneJob,
			wipJob.JobID:  &wipJob,
		},
	}

	curCaller := CallerInfo{}
	subs := map[string]bool{}
	fixedNow := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)

	h := NewHandlers(HandlerDeps{
		Jobs:        lookup,
		Identity:    identityFunc(func(*http.Request) CallerInfo { return curCaller }),
		Entitlement: stubEntitlement{subs: subs},
		Config:      Config{AuthEnabled: true, MaxBundleBytes: DefaultMaxBundleBytes},
		NowFunc:     func() time.Time { return fixedNow },
	})
	mux := http.NewServeMux()
	h.Register(mux)

	// 1. Invalid mode -> 400 JSON (no ZIP header!)
	curCaller = CallerInfo{UserID: "u_creator", Role: "user", Authenticated: true}
	subs["u_creator"] = true
	recBadMode := httptest.NewRecorder()
	mux.ServeHTTP(recBadMode, httptest.NewRequest(http.MethodGet, "/api/jobs/"+doneJob.JobID+"/jianying-draft?mode=invalid", nil))
	if recBadMode.Code != http.StatusBadRequest || strings.Contains(recBadMode.Header().Get("Content-Type"), "zip") {
		t.Fatalf("expected 400 JSON on invalid mode, got %d ct=%q", recBadMode.Code, recBadMode.Header().Get("Content-Type"))
	}

	// 2. Unauthenticated -> 401
	curCaller = CallerInfo{}
	rec401 := httptest.NewRecorder()
	mux.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/api/jobs/"+doneJob.JobID+"/jianying-draft", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth, got %d", rec401.Code)
	}

	// 3. Non-owner -> 403 FORBIDDEN
	curCaller = CallerInfo{UserID: "u_intruder", Role: "user", Authenticated: true}
	subs["u_intruder"] = true
	rec403Owner := httptest.NewRecorder()
	mux.ServeHTTP(rec403Owner, httptest.NewRequest(http.MethodGet, "/api/jobs/"+doneJob.JobID+"/jianying-draft", nil))
	if rec403Owner.Code != http.StatusForbidden {
		t.Fatalf("expected 403 non-owner, got %d", rec403Owner.Code)
	}

	// 4. Owner without creator subscription -> 403 SUBSCRIPTION_REQUIRED (no ZIP header!)
	curCaller = CallerInfo{UserID: "u_creator", Role: "user", Authenticated: true}
	delete(subs, "u_creator")
	rec403Sub := httptest.NewRecorder()
	mux.ServeHTTP(rec403Sub, httptest.NewRequest(http.MethodGet, "/api/jobs/"+doneJob.JobID+"/jianying-draft", nil))
	if rec403Sub.Code != http.StatusForbidden {
		t.Fatalf("expected 403 SUBSCRIPTION_REQUIRED, got %d body=%s", rec403Sub.Code, rec403Sub.Body.String())
	}
	var errResp apiError
	_ = json.Unmarshal(rec403Sub.Body.Bytes(), &errResp)
	if errResp.Code != CodeSubscriptionRequired || rec403Sub.Header().Get("X-Draft-Media-Included") != "" {
		t.Fatalf("unexpected 403 sub response: err=%+v hdr=%q", errResp, rec403Sub.Header().Get("X-Draft-Media-Included"))
	}

	// 5. Subscribed owner + job not done -> 409 JOB_NOT_DONE
	subs["u_creator"] = true
	rec409 := httptest.NewRecorder()
	mux.ServeHTTP(rec409, httptest.NewRequest(http.MethodGet, "/api/jobs/"+wipJob.JobID+"/jianying-draft", nil))
	if rec409.Code != http.StatusConflict {
		t.Fatalf("expected 409 JOB_NOT_DONE, got %d", rec409.Code)
	}

	// 6. Subscribed owner + mode=full -> 200 valid ZIP with zip.Store clips & 1080x1920 microsecond timeline
	recFull := httptest.NewRecorder()
	mux.ServeHTTP(recFull, httptest.NewRequest(http.MethodGet, "/api/jobs/"+doneJob.JobID+"/jianying-draft?mode=full", nil))
	if recFull.Code != http.StatusOK {
		t.Fatalf("expected 200 full zip, got %d body=%s", recFull.Code, recFull.Body.String())
	}
	if recFull.Header().Get("Content-Type") != "application/zip" ||
		recFull.Header().Get("X-Draft-Media-Included") != "true" ||
		recFull.Header().Get("Cache-Control") != "private, no-store" ||
		!strings.Contains(recFull.Header().Get("Content-Disposition"), "dotamoment-7f9a1b2c3d4e5f60-jianying.zip") {
		t.Fatalf("unexpected zip headers: %+v", recFull.Header())
	}

	zr, err := zip.NewReader(bytes.NewReader(recFull.Body.Bytes()), int64(recFull.Body.Len()))
	if err != nil {
		t.Fatalf("open returned zip: %v", err)
	}
	root := "DotaMoment_7f9a1b2c3d4e5f60_JianYing/"
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		entries[f.Name] = f
	}
	for _, required := range []string{
		root + "draft_content.json",
		root + "draft_meta_info.json",
		root + "README.txt",
		root + "clips/clip-01.mp4",
		root + "clips/clip-02.mp4",
	} {
		if _, ok := entries[required]; !ok {
			t.Fatalf("missing required zip entry %q (have %d entries)", required, len(entries))
		}
	}
	if _, leaked := entries[root+"clips/secret.txt"]; leaked {
		t.Fatalf("unexpected secret.txt leaked into draft zip")
	}
	if _, leaked := entries[root+"clips/clip-1.mp4"]; leaked {
		t.Fatalf("unexpected non-matching clip-1.mp4 leaked into draft zip")
	}
	// Verify zip.Store on .mp4 files
	if entries[root+"clips/clip-01.mp4"].Method != zip.Store || entries[root+"clips/clip-02.mp4"].Method != zip.Store {
		t.Fatalf("expected zip.Store on mp4 clips, got %v / %v", entries[root+"clips/clip-01.mp4"].Method, entries[root+"clips/clip-02.mp4"].Method)
	}
	// Verify clip-01.mp4 bytes match verbatim
	rc, err := entries[root+"clips/clip-01.mp4"].Open()
	if err != nil {
		t.Fatalf("open clip-01.mp4 in zip: %v", err)
	}
	gotClip1, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(gotClip1, clip1Data) {
		t.Fatalf("clip-01.mp4 bytes mismatch")
	}

	// Validate draft_content.json structure, canvas, microsecond timeline, and tracks
	contentBytes := readZipEntry(t, entries[root+"draft_content.json"])
	var content jianyingDraftContent
	if err := json.Unmarshal(contentBytes, &content); err != nil {
		t.Fatalf("unmarshal draft_content.json: %v", err)
	}
	// Clip 1: 36.5s = 36_500_000us, Clip 2: 20s = 20_000_000us -> total 56_500_000us
	if content.CanvasConfig.Width != 1080 || content.CanvasConfig.Height != 1920 || content.FPS != 60 {
		t.Fatalf("unexpected canvas/fps: %+v fps=%d", content.CanvasConfig, content.FPS)
	}
	if content.Duration != 56_500_000 {
		t.Fatalf("expected duration=56500000us, got %d", content.Duration)
	}
	if len(content.Materials.Videos) != 2 || len(content.Materials.Texts) != 2 || content.Materials.Audios == nil {
		t.Fatalf("unexpected materials: %+v", content.Materials)
	}
	if !strings.HasPrefix(content.Materials.Videos[0].Path, jianyingDraftPathPlaceholder+"/clips/clip-01.mp4") {
		t.Fatalf("unexpected placeholder path: %q", content.Materials.Videos[0].Path)
	}
	if !strings.Contains(content.Materials.Texts[0].Content, "买活反杀 · 20:05") {
		t.Fatalf("expected Chinese highlight title in text material, got %q", content.Materials.Texts[0].Content)
	}
	if len(content.Tracks) != 3 || content.Tracks[0].Type != "video" || content.Tracks[1].Type != "text" || content.Tracks[2].Type != "audio" {
		t.Fatalf("unexpected tracks: %+v", content.Tracks)
	}
	// Check non-overlapping sequential video timeline and <=3s text markers
	vSegs := content.Tracks[0].Segments
	if vSegs[0].TargetTimeRange.Start != 0 || vSegs[0].TargetTimeRange.Duration != 36_500_000 ||
		vSegs[1].TargetTimeRange.Start != 36_500_000 || vSegs[1].TargetTimeRange.Duration != 20_000_000 {
		t.Fatalf("unexpected video timeline segments: %+v", vSegs)
	}
	tSegs := content.Tracks[1].Segments
	if tSegs[0].TargetTimeRange.Duration != 3_000_000 || tSegs[1].TargetTimeRange.Start != 36_500_000 || tSegs[1].TargetTimeRange.Duration != 3_000_000 {
		t.Fatalf("unexpected text timeline segments: %+v", tSegs)
	}

	// Validate draft_meta_info.json
	metaBytes := readZipEntry(t, entries[root+"draft_meta_info.json"])
	var meta jianyingDraftMetaInfo
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatalf("unmarshal draft_meta_info.json: %v", err)
	}
	if meta.TmDuration != 56_500_000 || !meta.DraftMediaIncluded || meta.TmDraftCreate != fixedNow.UnixMicro() {
		t.Fatalf("unexpected draft_meta_info: %+v", meta)
	}

	// 7. mode=meta -> X-Draft-Media-Included: false and no clips/* entries
	recMeta := httptest.NewRecorder()
	mux.ServeHTTP(recMeta, httptest.NewRequest(http.MethodGet, "/api/jobs/"+doneJob.JobID+"/jianying-draft?mode=meta", nil))
	if recMeta.Code != http.StatusOK || recMeta.Header().Get("X-Draft-Media-Included") != "false" {
		t.Fatalf("expected 200 meta zip with X-Draft-Media-Included=false, got %d hdr=%q", recMeta.Code, recMeta.Header().Get("X-Draft-Media-Included"))
	}
	zrMeta, err := zip.NewReader(bytes.NewReader(recMeta.Body.Bytes()), int64(recMeta.Body.Len()))
	if err != nil {
		t.Fatalf("open meta zip: %v", err)
	}
	for _, f := range zrMeta.File {
		if strings.Contains(f.Name, "/clips/") {
			t.Fatalf("mode=meta must not include clip files: found %q", f.Name)
		}
	}

	// 8. Over MaxBundleBytes -> automatic graceful downgrade X-Draft-Media-Included: false
	hSmallCap := NewHandlers(HandlerDeps{
		Jobs:        lookup,
		Identity:    stubIdentity{caller: CallerInfo{UserID: "u_creator", Role: "user", Authenticated: true}},
		Entitlement: stubEntitlement{subs: map[string]bool{"u_creator": true}},
		Config:      Config{AuthEnabled: true, MaxBundleBytes: 1024}, // smaller than clip1+clip2
	})
	muxSmall := http.NewServeMux()
	hSmallCap.Register(muxSmall)
	recCap := httptest.NewRecorder()
	muxSmall.ServeHTTP(recCap, httptest.NewRequest(http.MethodGet, "/api/jobs/"+doneJob.JobID+"/jianying-draft?mode=full", nil))
	if recCap.Code != http.StatusOK || recCap.Header().Get("X-Draft-Media-Included") != "false" {
		t.Fatalf("expected graceful downgrade when exceeding MaxBundleBytes, got %d hdr=%q", recCap.Code, recCap.Header().Get("X-Draft-Media-Included"))
	}
	zrCap, err := zip.NewReader(bytes.NewReader(recCap.Body.Bytes()), int64(recCap.Body.Len()))
	if err != nil {
		t.Fatalf("open downgraded zip: %v", err)
	}
	var readmeText string
	for _, f := range zrCap.File {
		if strings.Contains(f.Name, "/clips/") {
			t.Fatalf("oversized bundle must not include clips: %q", f.Name)
		}
		if strings.HasSuffix(f.Name, "/README.txt") {
			readmeText = string(readZipEntry(t, f))
		}
	}
	if !strings.Contains(readmeText, "超过单包上限") {
		t.Fatalf("expected README downgrade explanation, got: %s", readmeText)
	}

	// 9. AUTH_ENABLED=0 allows anonymous export without subscription
	hOpen := NewHandlers(HandlerDeps{
		Jobs:   lookup,
		Config: Config{AuthEnabled: false, MaxBundleBytes: DefaultMaxBundleBytes},
	})
	muxOpen := http.NewServeMux()
	hOpen.Register(muxOpen)
	recOpen := httptest.NewRecorder()
	muxOpen.ServeHTTP(recOpen, httptest.NewRequest(http.MethodGet, "/api/jobs/"+doneJob.JobID+"/jianying-draft", nil))
	if recOpen.Code != http.StatusOK || recOpen.Header().Get("X-Draft-Media-Included") != "true" {
		t.Fatalf("expected 200 open-mode draft zip, got %d hdr=%q", recOpen.Code, recOpen.Header().Get("X-Draft-Media-Included"))
	}
}

type identityFunc func(*http.Request) CallerInfo

func (f identityFunc) Caller(r *http.Request) CallerInfo { return f(r) }

func readZipEntry(t *testing.T, f *zip.File) []byte {
	t.Helper()
	rc, err := f.Open()
	if err != nil {
		t.Fatalf("open zip entry %s: %v", f.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read zip entry %s: %v", f.Name, err)
	}
	return data
}

func TestCopywriterDelegatesToAnalyzerSSOT(t *testing.T) {
	if got := ClipLabelCN("clutch_interrupt"); got != "极限断大" {
		t.Fatalf("ClipLabelCN(clutch_interrupt) = %q, want 极限断大", got)
	}
	if got := ClipLabelCN("TP COUNTERGANK"); got != "千里支援" {
		t.Fatalf("ClipLabelCN(TP COUNTERGANK) = %q, want 千里支援", got)
	}
	// ClipSnapshot.LabelCN 优先于 Type/Label 查表。
	if got := resolveClipLabelCN(ClipSnapshot{Type: "custom", Label: "CUSTOM", LabelCN: "高地极限断大"}); got != "高地极限断大" {
		t.Fatalf("resolveClipLabelCN should prefer explicit LabelCN, got %q", got)
	}
}

func TestPresetStoreShowCalloutPersistenceAndMigration(t *testing.T) {
	db := openCreatorTestDB(t)
	// 模拟无 show_callout 列的旧表，验证幂等增量迁移。
	const oldSchema = `
CREATE TABLE creator_presets (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL,
    name TEXT NOT NULL,
    template_ids_json TEXT NOT NULL,
    quality TEXT NOT NULL DEFAULT 'social',
    bgm TEXT NOT NULL DEFAULT '',
    watermark INTEGER,
    custom_tag TEXT NOT NULL DEFAULT '',
    is_default INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);`
	if _, err := db.Exec(oldSchema); err != nil {
		t.Fatalf("create legacy table: %v", err)
	}

	store, err := NewPresetStore(db)
	if err != nil {
		t.Fatalf("NewPresetStore migrate legacy: %v", err)
	}

	pFalse, err := store.Create("u_sc", CreatePresetInput{
		Name:        "无解说条预设",
		TemplateIDs: []string{"cinema-combat-16x9"},
		ShowCallout: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("create preset show_callout=false: %v", err)
	}
	if pFalse.ShowCallout == nil || *pFalse.ShowCallout {
		t.Fatalf("expected show_callout=false, got %+v", pFalse)
	}

	pNil, err := store.Create("u_sc", CreatePresetInput{
		Name:        "跟随模板预设",
		TemplateIDs: []string{"pro-cast-16x9"},
	})
	if err != nil {
		t.Fatalf("create preset show_callout=nil: %v", err)
	}
	if pNil.ShowCallout != nil {
		t.Fatalf("expected show_callout=nil, got %+v", pNil)
	}

	loaded, err := store.Get(pFalse.PresetID)
	if err != nil {
		t.Fatalf("get preset: %v", err)
	}
	if loaded.ShowCallout == nil || *loaded.ShowCallout {
		t.Fatalf("reloaded preset lost show_callout=false: %+v", loaded)
	}
}

func TestJianyingDraftCommentaryTrackAndKeyEventMarkers(t *testing.T) {
	job := &JobSnapshot{
		JobID:      "job_ws5_01",
		UserID:     "u_creator",
		MatchID:    9100001,
		Steam32ID:  12345,
		TemplateID: "pro-cast-16x9",
		Aspect:     "16:9",
		Width:      1920,
		Height:     1080,
		FPS:        60,
		Status:     "done",
		HeroCN:     "拉比克",
		Kills:      8,
		Deaths:     2,
		Assists:    20,
		Clips: []ClipSnapshot{
			{
				ID:       "clip-1",
				Type:     "clutch_interrupt",
				Label:    "CLUTCH INTERRUPT",
				LabelCN:  "极限断大",
				Summary:  "极限打断谜团黑洞，反杀斧王",
				StartSec: 600,
				EndSec:   612,
				Score:    62,
				KeyEvents: []KeyEventSnapshot{
					{Sec: 604.2, Type: "interrupt", Target: "npc_dota_hero_enigma", Role: "climax", Detail: "enigma_black_hole", Desc: "打断 谜团 黑洞"},
					{Sec: 607.5, Type: "kill", Target: "npc_dota_hero_axe", Role: "climax"},
				},
			},
			{
				ID:       "clip-2",
				Type:     "tp_countergank",
				Label:    "TP COUNTERGANK",
				LabelCN:  "千里支援",
				Summary:  "千里传送支援落地反打，击杀莉娜",
				StartSec: 900,
				EndSec:   910,
				Score:    56,
				KeyEvents: []KeyEventSnapshot{
					{Sec: 903.0, Type: "tp_arrival", Role: "setup", Detail: "item_tpscroll"},
				},
			},
		},
	}

	var buf bytes.Buffer
	fixedNow := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	if err := WriteJianyingDraftZip(&buf, job, false, nil, "meta", fixedNow); err != nil {
		t.Fatalf("WriteJianyingDraftZip: %v", err)
	}

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	var contentBytes []byte
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/draft_content.json") {
			contentBytes = readZipEntry(t, f)
		}
	}
	if len(contentBytes) == 0 {
		t.Fatal("missing draft_content.json")
	}

	var content jianyingDraftContent
	if err := json.Unmarshal(contentBytes, &content); err != nil {
		t.Fatalf("unmarshal draft_content.json: %v", err)
	}

	// 应有 4 条轨道：video + highlights text + commentary text (战况解说轨) + audio
	if len(content.Tracks) != 4 {
		t.Fatalf("expected 4 tracks with commentary track, got %d: %+v", len(content.Tracks), content.Tracks)
	}
	commTrack := content.Tracks[2]
	if commTrack.ID != "track-text-commentary" || commTrack.Type != "text" || commTrack.Name != "战况解说轨" || len(commTrack.Segments) != 2 {
		t.Fatalf("unexpected commentary track: %+v", commTrack)
	}
	if commTrack.Segments[0].TargetTimeRange.Start != 400_000 || commTrack.Segments[0].TargetTimeRange.Duration != 3_500_000 {
		t.Fatalf("unexpected commentary seg[0] timing: %+v", commTrack.Segments[0])
	}
	if commTrack.Segments[1].TargetTimeRange.Start != 12_400_000 {
		t.Fatalf("unexpected commentary seg[1] start (clip1=12s + 0.4s delay): %+v", commTrack.Segments[1])
	}

	// 文本素材中应含 lower_third 战况解说摘要
	foundSummaryMat := false
	for _, tm := range content.Materials.Texts {
		if tm.ID == "sub-mat-01" && strings.Contains(tm.Content, "极限打断谜团黑洞，反杀斧王") && strings.Contains(tm.Content, "lower_third") {
			foundSummaryMat = true
		}
	}
	if !foundSummaryMat {
		t.Fatalf("expected lower_third commentary text material sub-mat-01, got %+v", content.Materials.Texts)
	}

	// 验证微秒级 key_events 标记（clip1: 4.2s->4200000us, 7.5s->7500000us; clip2: 12s+3s->15000000us）
	if len(content.KeyEvents) != 3 {
		t.Fatalf("expected 3 key_event markers, got %+v", content.KeyEvents)
	}
	if content.KeyEvents[0].TimeUS != 4_200_000 || content.KeyEvents[0].Description != "打断 谜团 黑洞" {
		t.Fatalf("unexpected key_event[0]: %+v", content.KeyEvents[0])
	}
	if content.KeyEvents[1].TimeUS != 7_500_000 || content.KeyEvents[1].Description != "击杀 斧王" {
		t.Fatalf("unexpected key_event[1] fallback desc: %+v", content.KeyEvents[1])
	}
	if content.KeyEvents[2].ClipID != "clip-2" || content.KeyEvents[2].ClipOffsetUS != 3_000_000 || content.KeyEvents[2].TimeUS != 15_000_000 || content.KeyEvents[2].Description != "传送支援落地" {
		t.Fatalf("unexpected key_event[2]: %+v", content.KeyEvents[2])
	}
}
