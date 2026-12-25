package jobs

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/web"
)

func seedHighlights(matchID, steam32ID int64) *analyzer.Highlights {
	return &analyzer.Highlights{
		MatchID: matchID, Steam32ID: steam32ID, PlayerSlot: 0,
		HeroName: "npc_dota_hero_monkey_king", TickRate: 30,
		Clips: []analyzer.Clip{{ID: "clip-1", Type: analyzer.TypeTripleKill, Label: analyzer.LabelTripleKill,
			StartTick: 1, EndTick: 2, StartSec: 1, EndSec: 2, Score: 50}},
	}
}

func writeTemplateYAML(t *testing.T, root, dir, content string) {
	t.Helper()
	p := filepath.Join(root, dir)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "template.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const yaml16x9 = `spec_version: 2
id: esports-clean-16x9
name: 电竞干净
description: 干净无遮挡 16:9
tier: free
extra_credits: 0
status: ga
is_default: true
canvas:
  width: 1920
  height: 1080
  fps: 60
layout:
  mode: fit
  crop_width_ratio: 1.0
  blur_sigma: 0
  fg_y_ratio: 0.5
transition:
  type: fade
  duration_sec: 0.3
badge:
  enabled: true
  position: top_left
  margin_x: 40
  margin_y: 40
  accent_color: "#f59e0b"
`

const yaml9x16 = `spec_version: 2
id: vertical-hype-9x16
name: 竖屏高燃
description: 竖屏高燃 9:16
tier: free
extra_credits: 0
status: ga
is_default: false
canvas:
  width: 1080
  height: 1920
  fps: 60
layout:
  mode: blur_pad
  crop_width_ratio: 0.62
  blur_sigma: 28
  fg_y_ratio: 0.50
transition:
  type: fade
  duration_sec: 0.5
badge:
  enabled: true
  position: bottom_center
  margin_x: 0
  margin_y: 260
  accent_color: "#ff3b5c"
`

// 模板目录不存在时返回内置兜底默认项，loaded=false。
func TestLoadTemplatesFallbackWhenMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "does-not-exist")
	list, def, loaded := LoadTemplates(dir)
	if loaded {
		t.Fatal("目录不存在时 loaded 应为 false")
	}
	if len(list) != 1 || list[0].ID != DefaultTemplateID || !list[0].IsDefault {
		t.Fatalf("兜底模板不符: %+v", list)
	}
	if def != DefaultTemplateID {
		t.Fatalf("default_template_id 应为 %s，实际 %s", DefaultTemplateID, def)
	}
	if list[0].Aspect != "16:9" || list[0].Width != 1920 || list[0].Height != 1080 || list[0].FPS != 60 {
		t.Fatalf("兜底模板字段不完整: %+v", list[0])
	}
}

// 空目录/全部非法模板时同样兜底。
func TestLoadTemplatesFallbackWhenEmptyOrInvalid(t *testing.T) {
	dir := t.TempDir()
	list, def, loaded := LoadTemplates(dir)
	if loaded || len(list) != 1 || def != DefaultTemplateID {
		t.Fatalf("空目录应兜底: loaded=%v list=%+v def=%s", loaded, list, def)
	}

	// id 与目录名不一致、aspect 非法、尺寸非法都应被忽略。
	writeTemplateYAML(t, dir, "mismatch-dir", yaml16x9)
	writeTemplateYAML(t, dir, "bad-aspect", `id: bad-aspect
name: Bad
aspect: "4:3"
width: 640
height: 480
fps: 30
`)
	writeTemplateYAML(t, dir, "bad-size", `id: bad-size
name: Bad
aspect: "16:9"
width: 0
height: 480
fps: 30
`)
	list, def, loaded = LoadTemplates(dir)
	if loaded || len(list) != 1 || def != DefaultTemplateID {
		t.Fatalf("全部非法时应兜底: loaded=%v list=%+v def=%s", loaded, list, def)
	}
}

// 实时扫描：is_default 排首位，其余按 id 升序；包含非法模板时目录级严格校验拒绝并触发兜底。
func TestLoadTemplatesSortAndValidate(t *testing.T) {
	dir := t.TempDir()
	writeTemplateYAML(t, dir, "esports-clean-16x9", yaml16x9)
	writeTemplateYAML(t, dir, "vertical-hype-9x16", yaml9x16)
	writeTemplateYAML(t, dir, "aaa-extra", `spec_version: 2
id: aaa-extra
name: 额外模板
description: 额外模板
tier: free
extra_credits: 0
status: ga
canvas:
  width: 1920
  height: 1080
  fps: 30
layout:
  mode: fit
  crop_width_ratio: 1.0
  blur_sigma: 0
  fg_y_ratio: 0.5
transition:
  type: fade
  duration_sec: 0.3
badge:
  enabled: false
  position: top_left
  margin_x: 0
  margin_y: 0
  accent_color: "#ffffff"
`)

	list, def, loaded := LoadTemplates(dir)
	if !loaded {
		t.Fatal("应加载到有效模板")
	}
	if def != "esports-clean-16x9" {
		t.Fatalf("默认模板应为 esports-clean-16x9，实际 %s", def)
	}
	if len(list) != 3 {
		t.Fatalf("应加载 3 个有效模板，实际 %d: %+v", len(list), list)
	}
	wantOrder := []string{"esports-clean-16x9", "aaa-extra", "vertical-hype-9x16"}
	for i, want := range wantOrder {
		if list[i].ID != want {
			t.Fatalf("第 %d 项应为 %s，实际 %s（顺序: %+v）", i, want, list[i].ID, list)
		}
	}
	if !list[0].IsDefault || list[1].IsDefault || list[2].IsDefault {
		t.Fatalf("is_default 标记不符: %+v", list)
	}
	if list[2].Aspect != "9:16" || list[2].Width != 1080 || list[2].Height != 1920 {
		t.Fatalf("竖屏模板字段不符: %+v", list[2])
	}

	// 加入非法 YAML 后，严格校验拒绝整目录并回落内置兜底。
	writeTemplateYAML(t, dir, "broken-yaml", "id: [not yaml")
	_, defBad, loadedBad := LoadTemplates(dir)
	if loadedBad || defBad != DefaultTemplateID {
		t.Fatalf("含非法模板时应严格拒绝并回落兜底: loaded=%v def=%s", loadedBad, defBad)
	}
}

// GET /api/templates：实时扫描 + 结构契约 + 目录删除后兜底。
func TestGetTemplatesAPI(t *testing.T) {
	srv, ts, _ := newTestServer(t)
	dir := t.TempDir()
	srv.TemplatesDir = dir
	writeTemplateYAML(t, dir, "esports-clean-16x9", yaml16x9)
	writeTemplateYAML(t, dir, "vertical-hype-9x16", yaml9x16)

	resp, body := doJSON(t, ts, http.MethodGet, "/api/templates", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/templates 应 200，实际 %d", resp.StatusCode)
	}
	if body["default_template_id"] != "esports-clean-16x9" {
		t.Fatalf("default_template_id 不符: %v", body["default_template_id"])
	}
	list, _ := body["templates"].([]any)
	if len(list) != 2 {
		t.Fatalf("应返回 2 个模板，实际 %d: %v", len(list), body)
	}
	first, _ := list[0].(map[string]any)
	second, _ := list[1].(map[string]any)
	if first["id"] != "esports-clean-16x9" || first["is_default"] != true {
		t.Fatalf("默认模板应排首位: %v", first)
	}
	if second["id"] != "vertical-hype-9x16" || second["aspect"] != "9:16" {
		t.Fatalf("第二项不符: %v", second)
	}
	for _, k := range []string{"id", "name", "description", "aspect", "width", "height", "fps", "is_default"} {
		if _, ok := first[k]; !ok {
			t.Fatalf("模板缺字段 %q: %v", k, first)
		}
	}

	// 目录消失后下一次请求实时回落到内置兜底。
	srv.TemplatesDir = filepath.Join(t.TempDir(), "gone")
	_, body2 := doJSON(t, ts, http.MethodGet, "/api/templates", nil)
	list2, _ := body2["templates"].([]any)
	if len(list2) != 1 {
		t.Fatalf("兜底应返回 1 项，实际 %v", body2)
	}
	only, _ := list2[0].(map[string]any)
	if only["id"] != DefaultTemplateID || body2["default_template_id"] != DefaultTemplateID {
		t.Fatalf("兜底返回不符: %v", body2)
	}
}

// POST /api/jobs：缺省取 default_template_id；已加载模板时非法 template_id 返回 400。
func TestCreateJobTemplateValidationAndDefault(t *testing.T) {
	srv, ts, store := newTestServer(t)
	blockAnalysis(t, srv)
	dir := t.TempDir()
	srv.TemplatesDir = dir
	writeTemplateYAML(t, dir, "esports-clean-16x9", yaml16x9)
	writeTemplateYAML(t, dir, "vertical-hype-9x16", yaml9x16)

	resp, body := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 111, "steam32_id": 222, "template_id": "no-such-template",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法模板应 400，实际 %d: %v", resp.StatusCode, body)
	}
	if list, _ := store.List(10); len(list) != 0 {
		t.Fatalf("非法模板不应建任务，实际 %d 条", len(list))
	}

	// 缺省 template_id 落到 default_template_id。
	resp2, body2 := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 111, "steam32_id": 222,
	})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("缺省模板创建应 200，实际 %d: %v", resp2.StatusCode, body2)
	}
	id, _ := body2["job_id"].(string)
	if id == "" || body2["template_id"] != "esports-clean-16x9" {
		t.Fatalf("返回体应带默认 template_id: %v", body2)
	}
	job, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if job.TemplateID != "esports-clean-16x9" {
		t.Fatalf("缺省应落默认模板，实际 %q", job.TemplateID)
	}

	// 指定存在的模板。
	resp3, body3 := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 333, "steam32_id": 444, "template_id": "vertical-hype-9x16",
	})
	if resp3.StatusCode != http.StatusOK || body3["template_id"] != "vertical-hype-9x16" {
		t.Fatalf("指定模板创建失败: %d %v", resp3.StatusCode, body3)
	}
}

// 三元组去重：同局同玩家换模板新建任务；同三元组 force=false 复用；force=true 强制新建。
func TestCreateJobDedupeByTemplateTriple(t *testing.T) {
	srv, ts, store := newTestServer(t)
	blockAnalysis(t, srv)
	dir := t.TempDir()
	srv.TemplatesDir = dir
	writeTemplateYAML(t, dir, "esports-clean-16x9", yaml16x9)
	writeTemplateYAML(t, dir, "vertical-hype-9x16", yaml9x16)

	const matchID, steam32 = int64(9115058345), int64(1171243748)
	payload := func(tpl string, force bool) map[string]any {
		m := map[string]any{"match_id": matchID, "steam32_id": steam32, "template_id": tpl}
		if force {
			m["force"] = true
		}
		return m
	}

	resp1, b1 := doJSON(t, ts, http.MethodPost, "/api/jobs", payload("esports-clean-16x9", false))
	if resp1.StatusCode != http.StatusOK || b1["reused"] != nil {
		t.Fatalf("首次创建应新建: %d %v", resp1.StatusCode, b1)
	}
	id1, _ := b1["job_id"].(string)

	// 同三元组再次提交 → 复用。
	resp2, b2 := doJSON(t, ts, http.MethodPost, "/api/jobs", payload("esports-clean-16x9", false))
	if resp2.StatusCode != http.StatusOK || b2["reused"] != true || b2["job_id"] != id1 || b2["template_id"] != "esports-clean-16x9" {
		t.Fatalf("同三元组应复用 %s: %d %v", id1, resp2.StatusCode, b2)
	}

	// 换模板（同局同玩家）→ 必须新建，不复用旧模板成片。
	resp3, b3 := doJSON(t, ts, http.MethodPost, "/api/jobs", payload("vertical-hype-9x16", false))
	if resp3.StatusCode != http.StatusOK || b3["reused"] != nil {
		t.Fatalf("换模板应新建任务: %d %v", resp3.StatusCode, b3)
	}
	id2, _ := b3["job_id"].(string)
	if id2 == "" || id2 == id1 {
		t.Fatalf("换模板应生成新任务 ID: %v", b3)
	}
	if b3["template_id"] != "vertical-hype-9x16" {
		t.Fatalf("新任务 template_id 不符: %v", b3)
	}

	// 新模板同三元组再次提交 → 复用新任务。
	resp4, b4 := doJSON(t, ts, http.MethodPost, "/api/jobs", payload("vertical-hype-9x16", false))
	if resp4.StatusCode != http.StatusOK || b4["reused"] != true || b4["job_id"] != id2 {
		t.Fatalf("新模板三元组应复用 %s: %d %v", id2, resp4.StatusCode, b4)
	}

	// force=true 跳过三元组去重强制新建。
	resp5, b5 := doJSON(t, ts, http.MethodPost, "/api/jobs", payload("vertical-hype-9x16", true))
	if resp5.StatusCode != http.StatusOK || b5["reused"] != nil {
		t.Fatalf("force 应新建: %d %v", resp5.StatusCode, b5)
	}
	id3, _ := b5["job_id"].(string)
	if id3 == "" || id3 == id2 || id3 == id1 {
		t.Fatalf("force 应生成新任务 ID: %v", b5)
	}

	list, err := store.List(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("应有 3 条任务（16:9、9:16、force 新建），实际 %d", len(list))
	}
	j1, _ := store.Get(id1)
	j2, _ := store.Get(id2)
	j3, _ := store.Get(id3)
	if j1.TemplateID != "esports-clean-16x9" || j2.TemplateID != "vertical-hype-9x16" || j3.TemplateID != "vertical-hype-9x16" {
		t.Fatalf("任务 template_id 落库不符: %+v / %+v / %+v", j1, j2, j3)
	}
}

// claim 响应下发 template_id。
func TestClaimIncludesTemplateID(t *testing.T) {
	_, ts, store := newTestServer(t)
	if _, err := store.Create("tpljob", 9117197032, 170896543, "vertical-hype-9x16"); err != nil {
		t.Fatal(err)
	}
	h := seedHighlights(9117197032, 170896543)
	if err := store.SetReadyToRender("tpljob", h, store.DemPath(9117197032)); err != nil {
		t.Fatal(err)
	}

	resp, got := doJSON(t, ts, http.MethodPost, "/api/worker/claim", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("领取应 200，实际 %d", resp.StatusCode)
	}
	if got["template_id"] != "vertical-hype-9x16" {
		t.Fatalf("claim 应下发 template_id，实际 %v", got["template_id"])
	}

	// Job JSON 也包含 template_id。
	_, job := doJSON(t, ts, http.MethodGet, "/api/jobs/tpljob", nil)
	if job["template_id"] != "vertical-hype-9x16" {
		t.Fatalf("Job JSON 缺 template_id: %v", job)
	}
}

// 旧库无 template_id 列：Open 自动幂等迁移，旧记录落到默认模板且可被默认模板三元组复用。
func TestStoreMigrateLegacyDBAddsTemplateID(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "jobs.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	const legacySchema = `
CREATE TABLE jobs (
	id TEXT PRIMARY KEY,
	match_id INTEGER NOT NULL,
	steam32_id INTEGER NOT NULL,
	status TEXT NOT NULL,
	stage TEXT NOT NULL DEFAULT '',
	progress INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	highlights TEXT NOT NULL DEFAULT '',
	replay_path TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
INSERT INTO jobs (id, match_id, steam32_id, status, stage, progress, created_at, updated_at)
VALUES ('legacy', 123, 456, 'done', 'rendered', 100, 1000, 1000);
`
	if _, err := db.Exec(legacySchema); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(dir)
	if err != nil {
		t.Fatalf("打开旧库应自动迁移: %v", err)
	}
	defer store.Close()

	job, err := store.Get("legacy")
	if err != nil {
		t.Fatalf("迁移后读取旧任务失败: %v", err)
	}
	if job.TemplateID != DefaultTemplateID {
		t.Fatalf("旧记录 template_id 应回填默认值 %s，实际 %q", DefaultTemplateID, job.TemplateID)
	}

	// 幂等：再打开一次不报错。
	store2, err := Open(dir)
	if err != nil {
		t.Fatalf("重复打开迁移应幂等: %v", err)
	}
	store2.Close()

	// 旧记录参与默认模板三元组复用。
	reusable, err := store.FindReusable(123, 456, DefaultTemplateID)
	if err != nil {
		t.Fatal(err)
	}
	if reusable == nil || reusable.ID != "legacy" {
		t.Fatalf("旧记录应能被默认模板复用: %+v", reusable)
	}
	other, err := store.FindReusable(123, 456, "vertical-hype-9x16")
	if err != nil {
		t.Fatal(err)
	}
	if other != nil {
		t.Fatalf("换模板不应复用旧模板任务: %+v", other)
	}
}

// Store.FindReusable 按三元组隔离。
func TestStoreFindReusableByTemplate(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Create("a", 100, 200, "esports-clean-16x9"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create("b", 100, 200, "vertical-hype-9x16"); err != nil {
		t.Fatal(err)
	}
	gotA, err := s.FindReusable(100, 200, "esports-clean-16x9")
	if err != nil || gotA == nil || gotA.ID != "a" {
		t.Fatalf("16:9 应命中 a: %+v %v", gotA, err)
	}
	gotB, err := s.FindReusable(100, 200, "vertical-hype-9x16")
	if err != nil || gotB == nil || gotB.ID != "b" {
		t.Fatalf("9:16 应命中 b: %+v %v", gotB, err)
	}
	if got, err := s.FindReusable(100, 200, "unknown"); err != nil || got != nil {
		t.Fatalf("未知模板不应复用: %+v %v", got, err)
	}
}

// 单页包含模板下拉框与换模板重剪契约标记。
func TestIndexHasTemplateControls(t *testing.T) {
	store := newTestStore(t)
	srv := NewServer(store, web.IndexHTML)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, err := ts.Client().Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	html := string(raw)
	for _, want := range []string{`id="template"`, "/api/templates", "换模板重剪", "template_id", "templateName"} {
		if !strings.Contains(html, want) {
			t.Fatalf("单页缺少模板交互标记 %q", want)
		}
	}
	// 全局圆角规则包含 select，禁止组件级焦点环/圆角覆盖。
	if !strings.Contains(html, "a, button, input, select, video { border-radius: var(--radius); }") {
		t.Fatal("全局圆角规则未包含 select")
	}
}

// 保证测试 JSON 字段名与跨卡契约一致。
func TestTemplateJSONFieldNames(t *testing.T) {
	raw, err := json.Marshal(Template{ID: "x", Name: "n", Description: "d", Aspect: "16:9", Width: 1, Height: 2, FPS: 3, IsDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "name", "description", "aspect", "width", "height", "fps", "is_default"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("Template JSON 缺字段 %q: %s", k, raw)
		}
	}
}

func TestTemplateSampleAndPosterEndpoints(t *testing.T) {
	store := newTestStore(t)
	tplDir := t.TempDir()
	writeTemplateYAML(t, tplDir, "esports-clean-16x9", yaml16x9)
	samplesDir := filepath.Join(store.DataDir(), "samples")
	if err := os.MkdirAll(samplesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(samplesDir, "esports-clean-16x9.mp4"), []byte("fake-mp4-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(samplesDir, "esports-clean-16x9.jpg"), []byte("fake-jpg-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(store, web.IndexHTML)
	srv.TemplatesDir = tplDir
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// /api/templates 应自动探测并附带 has_sample / sample_url / poster_url。
	resp, err := ts.Client().Get(ts.URL + "/api/templates")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var listResp struct {
		Templates []Template `json:"templates"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Templates) != 1 || !listResp.Templates[0].HasSample ||
		listResp.Templates[0].SampleURL != "/api/templates/esports-clean-16x9/sample" ||
		listResp.Templates[0].PosterURL != "/api/templates/esports-clean-16x9/poster" {
		t.Fatalf("样片元数据不符: %+v", listResp.Templates)
	}

	// /sample 与 /poster 应返回 200 与正确 Content-Type。
	for _, tc := range []struct {
		path string
		ct   string
		body string
	}{
		{"/api/templates/esports-clean-16x9/sample", "video/mp4", "fake-mp4-data"},
		{"/api/templates/esports-clean-16x9/poster", "image/jpeg", "fake-jpg-data"},
	} {
		r, err := ts.Client().Get(ts.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK || !strings.HasPrefix(r.Header.Get("Content-Type"), tc.ct) || string(raw) != tc.body {
			t.Fatalf("%s 响应不符: status=%d ct=%q body=%q", tc.path, r.StatusCode, r.Header.Get("Content-Type"), string(raw))
		}
	}

	// 非法 ID 返回 400，缺失样片返回 404。
	bad, err := ts.Client().Get(ts.URL + "/api/templates/INVALID_ID/sample")
	if err != nil {
		t.Fatal(err)
	}
	bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法模板 ID 应返回 400，实际 %d", bad.StatusCode)
	}
	miss, err := ts.Client().Get(ts.URL + "/api/templates/no-such-tpl/sample")
	if err != nil {
		t.Fatal(err)
	}
	miss.Body.Close()
	if miss.StatusCode != http.StatusNotFound {
		t.Fatalf("缺失样片应返回 404，实际 %d", miss.StatusCode)
	}
}

func TestGetTemplatesIncludesContractMetadataAndPricing(t *testing.T) {
	srv, ts, _ := newTestServer(t)
	dir := t.TempDir()
	srv.TemplatesDir = dir

	if err := os.MkdirAll(filepath.Join(dir, "_assets", "bgm"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "_assets", "bgm", "epic.mp3"), []byte("fake-epic-mp3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "_assets", "bgm", "edm.mp3"), []byte("fake-edm-mp3"), 0o644); err != nil {
		t.Fatal(err)
	}

	pricing := billing.DefaultPricingConfig()
	srv.PolicyEngine = billing.NewPolicyEngine(pricing)
	srv.WirePolicyTemplates(srv.PolicyEngine)

	writeTemplateYAML(t, dir, "cinema-combat-16x9", `spec_version: 2
id: cinema-combat-16x9
name: "电影级战斗混剪 (16:9)"
description: "横屏默认模板"
tier: free
extra_credits: 0
status: ga
is_default: true
canvas:
  width: 1920
  height: 1080
  fps: 60
layout:
  mode: fit
  crop_width_ratio: 1.0
  blur_sigma: 0
  fg_y_ratio: 0.5
transition:
  type: hblur
  duration_sec: 0.28
badge:
  enabled: true
  position: top_left
  margin_x: 56
  margin_y: 138
  accent_color: "#f59e0b"
audio:
  bgm_file: "epic"
  bgm_volume: 0.36
  duck_game_volume: 0.78
`)
	writeTemplateYAML(t, dir, "phonk-montage-9x16", `spec_version: 2
id: phonk-montage-9x16
name: "Phonk 暗黑踩点 (9:16)"
description: "高阶竖屏模板"
tier: premium
extra_credits: 5
status: ga
is_default: false
canvas:
  width: 1080
  height: 1920
  fps: 60
layout:
  mode: blur_pad
  crop_width_ratio: 0.64
  blur_sigma: 34
  fg_y_ratio: 0.45
transition:
  type: fadeblack
  duration_sec: 0.22
badge:
  enabled: true
  position: top_left
  margin_x: 32
  margin_y: 446
  accent_color: "#ff1e56"
audio:
  bgm_file: "edm"
  bgm_volume: 0.36
  duck_game_volume: 0.78
`)

	resp, body := doJSON(t, ts, http.MethodGet, "/api/templates", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/templates status=%d body=%v", resp.StatusCode, body)
	}
	list, _ := body["templates"].([]any)
	if len(list) != 2 {
		t.Fatalf("expected 2 templates, got %v", list)
	}

	first := list[0].(map[string]any)
	if first["id"] != "cinema-combat-16x9" ||
		first["aspect"] != "16:9" ||
		first["default_bgm"] != "epic" ||
		first["is_premium"] != false ||
		first["extra_credits"] != float64(0) ||
		len(first["template_hash"].(string)) != 64 {
		t.Fatalf("unexpected standard template metadata: %+v", first)
	}

	second := list[1].(map[string]any)
	if second["id"] != "phonk-montage-9x16" ||
		second["aspect"] != "9:16" ||
		second["default_bgm"] != "edm" ||
		second["is_premium"] != true ||
		second["extra_credits"] != float64(5) ||
		second["tier"] != "premium" {
		t.Fatalf("unexpected premium template metadata: %+v", second)
	}
}

func TestCatalogETagAndBGMCatalogAndWorkerSHA256Assets(t *testing.T) {
	srv, _, _ := newTestServer(t)
	srv.TemplatesDir = filepath.Join("..", "..", "templates")
	srv.WorkerToken = "secret-worker-token"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. GET /api/catalog returns catalog JSON with strong ETag; If-None-Match returns 304.
	r1, err := ts.Client().Get(ts.URL + "/api/catalog")
	if err != nil {
		t.Fatal(err)
	}
	raw1, _ := io.ReadAll(r1.Body)
	r1.Body.Close()
	etag := r1.Header.Get("ETag")
	if r1.StatusCode != http.StatusOK || etag == "" {
		t.Fatalf("GET /api/catalog status=%d etag=%q", r1.StatusCode, etag)
	}
	var catBody map[string]any
	if err := json.Unmarshal(raw1, &catBody); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if catBody["catalog_hash"] == "" {
		t.Fatalf("missing catalog_hash: %v", catBody)
	}
	req304, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/catalog", nil)
	req304.Header.Set("If-None-Match", etag)
	r304, err := ts.Client().Do(req304)
	if err != nil {
		t.Fatal(err)
	}
	r304.Body.Close()
	if r304.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 for matching ETag, got %d", r304.StatusCode)
	}

	// 2. GET /api/assets/bgm serves _index.yaml BGM catalog.
	rBGM, bodyBGM := doJSON(t, ts, http.MethodGet, "/api/assets/bgm", nil)
	if rBGM.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/assets/bgm status=%d", rBGM.StatusCode)
	}
	bgmItems, _ := bodyBGM["items"].([]any)
	if len(bgmItems) < 3 {
		t.Fatalf("expected >= 3 BGM items, got %v", bgmItems)
	}

	// 3. GET /api/worker/assets/sha256/{hash}: auth required, rejects bad/unknown hash, serves whitelisted hash.
	snap, err := srv.templateSnapshot()
	if err != nil {
		t.Fatalf("templateSnapshot: %v", err)
	}
	sp, ok := snap.Get("cinema-combat-16x9")
	if !ok || len(sp.Assets) == 0 {
		t.Fatalf("expected assets on cinema-combat-16x9: %+v", sp.Assets)
	}
	targetAsset := sp.Assets[0]

	// Missing token -> 401
	unauth, err := ts.Client().Get(ts.URL + "/api/worker/assets/sha256/" + targetAsset.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without worker token, got %d", unauth.StatusCode)
	}

	// Bad hash -> 400
	reqBad, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/worker/assets/sha256/not-a-valid-sha256", nil)
	reqBad.Header.Set("Authorization", "Bearer secret-worker-token")
	rBad, _ := ts.Client().Do(reqBad)
	rBad.Body.Close()
	if rBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad hash, got %d", rBad.StatusCode)
	}

	// Unknown valid-format hash -> 404
	reqMiss, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/worker/assets/sha256/"+strings.Repeat("a", 64), nil)
	reqMiss.Header.Set("Authorization", "Bearer secret-worker-token")
	rMiss, _ := ts.Client().Do(reqMiss)
	rMiss.Body.Close()
	if rMiss.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown hash, got %d", rMiss.StatusCode)
	}

	// Whitelisted hash -> 200 with exact size and X-Content-SHA256 header
	reqOK, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/worker/assets/sha256/"+targetAsset.SHA256, nil)
	reqOK.Header.Set("Authorization", "Bearer secret-worker-token")
	rOK, err := ts.Client().Do(reqOK)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := io.ReadAll(rOK.Body)
	rOK.Body.Close()
	if rOK.StatusCode != http.StatusOK || int64(len(payload)) != targetAsset.SizeBytes || rOK.Header.Get("X-Content-SHA256") != targetAsset.SHA256 {
		t.Fatalf("unexpected asset response: status=%d len=%d want=%d hdr=%q",
			rOK.StatusCode, len(payload), targetAsset.SizeBytes, rOK.Header.Get("X-Content-SHA256"))
	}
}

func TestExperimentalTemplateHiddenFromPickerYetRenderable(t *testing.T) {
	srv, ts, _ := newTestServer(t)
	blockAnalysis(t, srv)
	dir := t.TempDir()
	srv.TemplatesDir = dir
	writeTemplateYAML(t, dir, "esports-clean-16x9", yaml16x9)
	writeTemplateYAML(t, dir, "proto-exp-16x9", `spec_version: 2
id: proto-exp-16x9
name: 实验模板
description: 仅支持克隆重剪
tier: free
extra_credits: 0
status: experimental
is_default: false
canvas:
  width: 1920
  height: 1080
  fps: 60
layout:
  mode: fit
  crop_width_ratio: 1.0
  blur_sigma: 0
  fg_y_ratio: 0.5
transition:
  type: fade
  duration_sec: 0.3
badge:
  enabled: false
  position: top_left
  margin_x: 0
  margin_y: 0
  accent_color: "#ffffff"
`)

	// GET /api/templates must hide experimental template.
	_, body := doJSON(t, ts, http.MethodGet, "/api/templates", nil)
	list, _ := body["templates"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != "esports-clean-16x9" {
		t.Fatalf("experimental template must be hidden from picker: %v", list)
	}

	// POST /api/jobs must still accept experimental template for clone/re-render safety.
	resp, jobBody := doJSON(t, ts, http.MethodPost, "/api/jobs", map[string]any{
		"match_id": 888001, "steam32_id": 999001, "template_id": "proto-exp-16x9",
	})
	if resp.StatusCode != http.StatusOK || jobBody["template_id"] != "proto-exp-16x9" {
		t.Fatalf("experimental template must remain renderable via POST /api/jobs: status=%d body=%v", resp.StatusCode, jobBody)
	}
}
