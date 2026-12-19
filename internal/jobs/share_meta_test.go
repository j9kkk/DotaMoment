package jobs

import (
	"bytes"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

const sampleShareBaseHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<title>DotaMoment · Dota 2 高光视频生成器</title>
<link rel="icon" href="data:,">
</head>
<body><main>DotaMoment Player</main></body>
</html>`

func TestInjectShareMetaNilJobUnchanged(t *testing.T) {
	base := []byte(sampleShareBaseHTML)
	got := InjectShareMeta(base, nil, "https://dotamoment.cn", "https://cdn.example.com/p.jpg")
	if !bytes.Equal(got, base) {
		t.Fatalf("InjectShareMeta(job=nil) modified HTML:\ngot:  %s\nwant: %s", got, base)
	}
}

func TestInjectShareMetaWithHighlightsAndPoster(t *testing.T) {
	win := true
	job := &Job{
		ID:         "job_abc123",
		MatchID:    8000123456,
		TemplateID: "epic_montage",
		Status:     StatusDone,
		RenderOptions: &RenderOptions{
			CustomTag: "五杀收官",
		},
		Highlights: &analyzer.Highlights{
			HeroName: "npc_dota_hero_nevermore",
			HeroCN:   "影魔",
			Kills:    18,
			Deaths:   2,
			Assists:  11,
			Win:      &win,
			Clips: []analyzer.Clip{
				{ID: "c1", Label: "暴走"},
				{ID: "c2", Label: "三杀"},
				{ID: "c3", Label: "暴走"}, // 重复标签应去重
			},
		},
	}

	out := string(InjectShareMeta([]byte(sampleShareBaseHTML), job, "https://dotamoment.cn/", "/api/jobs/job_abc123/poster"))

	wantTitle := "<title>影魔 18/2/11 高光时刻 · DotaMoment</title>"
	if !strings.Contains(out, wantTitle) {
		t.Fatalf("missing replaced title %q in:\n%s", wantTitle, out)
	}
	if strings.Contains(out, "Dota 2 高光视频生成器</title>") {
		t.Fatalf("original <title> should be replaced:\n%s", out)
	}

	for _, want := range []string{
		`<meta property="og:title" content="影魔 18/2/11 高光时刻 · DotaMoment">`,
		`<meta property="og:type" content="video.other">`,
		`<meta property="og:url" content="https://dotamoment.cn/share/job_abc123">`,
		`<meta property="og:image" content="https://dotamoment.cn/api/jobs/job_abc123/poster">`,
		`<meta name="twitter:card" content="summary_large_image">`,
		`影魔 18/2/11 · 胜利 · 暴走、三杀 · 五杀收官 · 对局 #8000123456`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing expected meta fragment %q in:\n%s", want, out)
		}
	}

	// 确认 meta 注入在 </head> 之前且 <body> 保持完整
	ogIdx := strings.Index(out, `property="og:title"`)
	headEndIdx := strings.Index(out, "</head>")
	if ogIdx < 0 || headEndIdx < 0 || ogIdx > headEndIdx {
		t.Fatalf("og:title must be injected before </head> (ogIdx=%d, headEndIdx=%d)", ogIdx, headEndIdx)
	}
	if !strings.Contains(out, "<main>DotaMoment Player</main>") {
		t.Fatal("body content was unexpectedly altered")
	}
}

func TestInjectShareMetaHeroAndPosterFallbacks(t *testing.T) {
	loss := false
	job := &Job{
		ID:         "job_fb",
		MatchID:    12345,
		TemplateID: "classic_highlight",
		Highlights: &analyzer.Highlights{
			HeroName: "Shadow Fiend",
			HeroCN:   "",
			Kills:    9,
			Deaths:   5,
			Assists:  7,
			Win:      &loss,
		},
	}

	// 无 posterURL 时应回退到 {base}/api/templates/{template_id}/poster
	out := string(InjectShareMeta([]byte(sampleShareBaseHTML), job, "https://dotamoment.cn", ""))
	if !strings.Contains(out, `<title>Shadow Fiend 9/5/7 高光时刻 · DotaMoment</title>`) {
		t.Fatalf("HeroName fallback failed:\n%s", out)
	}
	if !strings.Contains(out, `<meta property="og:image" content="https://dotamoment.cn/api/templates/classic_highlight/poster">`) {
		t.Fatalf("template poster fallback failed:\n%s", out)
	}
	if !strings.Contains(out, "败北") {
		t.Fatalf("expected loss label in description:\n%s", out)
	}

	// 绝对 CDN posterURL 不应重复拼接 baseURL
	cdnPoster := "https://cdn.dotamoment.cn/outputs/job_fb-r0.jpg"
	outCDN := string(InjectShareMeta([]byte(sampleShareBaseHTML), job, "https://dotamoment.cn", cdnPoster))
	if !strings.Contains(outCDN, `<meta property="og:image" content="https://cdn.dotamoment.cn/outputs/job_fb-r0.jpg">`) {
		t.Fatalf("absolute CDN posterURL altered unexpectedly:\n%s", outCDN)
	}
}

func TestInjectShareMetaEscapesMaliciousXSSInputs(t *testing.T) {
	job := &Job{
		ID:         `job"'><script>x</script>`,
		MatchID:    999,
		TemplateID: "tpl1",
		RenderOptions: &RenderOptions{
			CustomTag: `"><script>alert('tag')</script>'`,
		},
		Highlights: &analyzer.Highlights{
			HeroCN:  `影魔</title><script>alert("xss")</script>'`,
			Kills:   10,
			Deaths:  1,
			Assists: 5,
			Clips: []analyzer.Clip{
				{Label: `<img src=x onerror="alert(1)">`},
			},
		},
	}

	out := string(InjectShareMeta([]byte(sampleShareBaseHTML), job, "https://dotamoment.cn", `https://cdn.example.com/a"'>.jpg`))

	// 绝不能出现未转义的 <script> 或 </title><script> 或属性闭合逃逸
	for _, forbidden := range []string{
		"<script>",
		"</script>",
		"<img src=x",
		`alert("xss")`,
		`alert('tag')`,
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("output contains unescaped malicious substring %q:\n%s", forbidden, out)
		}
	}

	// 确认转义后的内容确实存在（被严格转义而非静默丢弃）
	for _, escaped := range []string{
		"&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;&#39;",
		"&#34;&gt;&lt;script&gt;alert(&#39;tag&#39;)&lt;/script&gt;&#39;",
		"&lt;img src=x onerror=&#34;alert(1)&#34;&gt;",
	} {
		if !strings.Contains(out, escaped) {
			t.Errorf("expected HTML-escaped fragment %q in output:\n%s", escaped, out)
		}
	}
}

func TestInjectShareMetaJobWithoutHighlights(t *testing.T) {
	job := &Job{
		ID:         "job_analyzing",
		MatchID:    778899,
		TemplateID: "default",
		Status:     StatusAnalyzing,
	}

	out := string(InjectShareMeta([]byte(sampleShareBaseHTML), job, "https://dotamoment.cn", ""))
	if !strings.Contains(out, "<title>对局 #778899 高光时刻 · DotaMoment</title>") {
		t.Fatalf("unexpected title for job without highlights:\n%s", out)
	}
	if !strings.Contains(out, `<meta property="og:url" content="https://dotamoment.cn/share/job_analyzing">`) {
		t.Fatalf("missing og:url:\n%s", out)
	}
}

func TestResolvePublicBaseURL(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://dotamoment.local:8080/share/1", nil)
	req.Header.Set("X-Forwarded-Proto", "https")

	if got := ResolvePublicBaseURL(req, "https://dotamoment.cn/", false); got != "https://dotamoment.cn" {
		t.Fatalf("configured base = %q, want https://dotamoment.cn", got)
	}
	if got := ResolvePublicBaseURL(req, "", false); got != "http://dotamoment.local:8080" {
		t.Fatalf("trustProxy=false got %q, want http://dotamoment.local:8080", got)
	}
	if got := ResolvePublicBaseURL(req, "", true); got != "https://dotamoment.local:8080" {
		t.Fatalf("trustProxy=true got %q, want https://dotamoment.local:8080", got)
	}

	tlsReq := httptest.NewRequest(http.MethodGet, "https://secure.example.com/share/1", nil)
	tlsReq.TLS = &tls.ConnectionState{}
	if got := ResolvePublicBaseURL(tlsReq, "", false); got != "https://secure.example.com" {
		t.Fatalf("TLS req got %q, want https://secure.example.com", got)
	}
}
