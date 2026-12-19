package jobs

import (
	"bytes"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

var (
	htmlTitleTagRe = regexp.MustCompile(`(?is)<title\b[^>]*>.*?</title>`)
	htmlHeadEndRe  = regexp.MustCompile(`(?i)</head>`)
)

// ResolvePublicBaseURL 推断分享页对外可访问的站点基址：
// 优先使用显式配置的 PUBLIC_BASE_URL，否则回退到当前请求的 scheme + Host。
func ResolvePublicBaseURL(r *http.Request, configuredBaseURL string, trustProxy bool) string {
	if base := strings.TrimRight(strings.TrimSpace(configuredBaseURL), "/"); base != "" {
		return base
	}
	if r == nil || strings.TrimSpace(r.Host) == "" {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if trustProxy {
		if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
			// 多级代理可能以逗号分隔，取最左侧原始协议。
			if idx := strings.IndexByte(proto, ','); idx >= 0 {
				proto = strings.TrimSpace(proto[:idx])
			}
			if strings.EqualFold(proto, "https") {
				scheme = "https"
			} else if strings.EqualFold(proto, "http") {
				scheme = "http"
			}
		}
	}
	return scheme + "://" + strings.TrimSpace(r.Host)
}

// InjectShareMeta 为 /share/{id} 页面动态替换 <title> 并在 </head> 前注入 OpenGraph / Twitter 社交分享元信息。
// 当 job 为 nil 时原样返回 baseHTML，保持未知链接与既有单测契约不变。
func InjectShareMeta(baseHTML []byte, job *Job, publicBaseURL, posterURL string) []byte {
	if job == nil || len(baseHTML) == 0 {
		return baseHTML
	}

	title := buildShareTitle(job)
	desc := buildShareDescription(job)
	shareURL := buildShareURL(job, publicBaseURL)
	imageURL := buildShareImageURL(job, publicBaseURL, posterURL)

	escTitle := html.EscapeString(title)
	escDesc := html.EscapeString(desc)
	escURL := html.EscapeString(shareURL)
	escImage := html.EscapeString(imageURL)

	var meta strings.Builder
	meta.WriteString("\n<meta name=\"description\" content=\"")
	meta.WriteString(escDesc)
	meta.WriteString("\">\n<meta property=\"og:title\" content=\"")
	meta.WriteString(escTitle)
	meta.WriteString("\">\n<meta property=\"og:description\" content=\"")
	meta.WriteString(escDesc)
	meta.WriteString("\">\n<meta property=\"og:type\" content=\"video.other\">")
	if escURL != "" {
		meta.WriteString("\n<meta property=\"og:url\" content=\"")
		meta.WriteString(escURL)
		meta.WriteString("\">")
	}
	if escImage != "" {
		meta.WriteString("\n<meta property=\"og:image\" content=\"")
		meta.WriteString(escImage)
		meta.WriteString("\">")
	}
	meta.WriteString("\n<meta name=\"twitter:card\" content=\"summary_large_image\">")
	meta.WriteString("\n<meta name=\"twitter:title\" content=\"")
	meta.WriteString(escTitle)
	meta.WriteString("\">")
	meta.WriteString("\n<meta name=\"twitter:description\" content=\"")
	meta.WriteString(escDesc)
	meta.WriteString("\">")
	if escImage != "" {
		meta.WriteString("\n<meta name=\"twitter:image\" content=\"")
		meta.WriteString(escImage)
		meta.WriteString("\">")
	}
	meta.WriteByte('\n')

	titleElem := "<title>" + escTitle + "</title>"

	headLoc := htmlHeadEndRe.FindIndex(baseHTML)
	if headLoc == nil {
		// 极端降级：页面缺少 </head>，仅尝试替换首个 <title> 并前置 meta。
		out := baseHTML
		if loc := htmlTitleTagRe.FindIndex(out); loc != nil {
			var buf bytes.Buffer
			buf.Write(out[:loc[0]])
			buf.WriteString(titleElem)
			buf.WriteString(meta.String())
			buf.Write(out[loc[1]:])
			return buf.Bytes()
		}
		var buf bytes.Buffer
		buf.WriteString(titleElem)
		buf.WriteString(meta.String())
		buf.Write(out)
		return buf.Bytes()
	}

	headPart := baseHTML[:headLoc[0]]
	tailPart := baseHTML[headLoc[0]:]

	var out bytes.Buffer
	out.Grow(len(baseHTML) + meta.Len() + len(titleElem) + 16)

	if titleLoc := htmlTitleTagRe.FindIndex(headPart); titleLoc != nil {
		out.Write(headPart[:titleLoc[0]])
		out.WriteString(titleElem)
		out.Write(headPart[titleLoc[1]:])
	} else {
		out.Write(headPart)
		out.WriteByte('\n')
		out.WriteString(titleElem)
	}
	out.WriteString(meta.String())
	out.Write(tailPart)
	return out.Bytes()
}

func buildShareHero(job *Job) string {
	if job == nil || job.Highlights == nil {
		return ""
	}
	if cn := strings.TrimSpace(job.Highlights.HeroCN); cn != "" {
		return cn
	}
	return strings.TrimSpace(job.Highlights.HeroName)
}

func buildShareTitle(job *Job) string {
	if job.Highlights != nil {
		hero := buildShareHero(job)
		if hero == "" {
			hero = "Dota 2"
		}
		return fmt.Sprintf("%s %d/%d/%d 高光时刻 · DotaMoment",
			hero,
			job.Highlights.Kills,
			job.Highlights.Deaths,
			job.Highlights.Assists,
		)
	}
	if job.MatchID > 0 {
		return fmt.Sprintf("对局 #%d 高光时刻 · DotaMoment", job.MatchID)
	}
	return "Dota 2 高光时刻 · DotaMoment"
}

func buildShareDescription(job *Job) string {
	var parts []string
	if h := job.Highlights; h != nil {
		hero := buildShareHero(job)
		kda := fmt.Sprintf("%d/%d/%d", h.Kills, h.Deaths, h.Assists)
		if hero != "" {
			parts = append(parts, hero+" "+kda)
		} else {
			parts = append(parts, "战绩 "+kda)
		}
		if h.Win != nil {
			if *h.Win {
				parts = append(parts, "胜利")
			} else {
				parts = append(parts, "败北")
			}
		}
		if labels := collectClipLabels(h.Clips, 3); len(labels) > 0 {
			parts = append(parts, strings.Join(labels, "、"))
		}
	}
	if job.RenderOptions != nil {
		if tag := strings.TrimSpace(job.RenderOptions.CustomTag); tag != "" {
			parts = append(parts, tag)
		}
	}
	if job.MatchID > 0 {
		parts = append(parts, fmt.Sprintf("对局 #%d", job.MatchID))
	}
	if len(parts) == 0 {
		return "DotaMoment 自动生成的 Dota 2 精彩高光时刻"
	}
	return strings.Join(parts, " · ")
}

func collectClipLabels(clips []analyzer.Clip, limit int) []string {
	if len(clips) == 0 || limit <= 0 {
		return nil
	}
	seen := make(map[string]struct{}, limit)
	out := make([]string, 0, limit)
	for _, c := range clips {
		lbl := strings.TrimSpace(c.Label)
		if lbl == "" {
			continue
		}
		if _, ok := seen[lbl]; ok {
			continue
		}
		seen[lbl] = struct{}{}
		out = append(out, lbl)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func buildShareURL(job *Job, publicBaseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	id := strings.TrimSpace(job.ID)
	if id == "" {
		return base
	}
	path := "/share/" + url.PathEscape(id)
	if base == "" {
		return path
	}
	return base + path
}

func buildShareImageURL(job *Job, publicBaseURL, posterURL string) string {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	img := strings.TrimSpace(posterURL)
	if img == "" {
		if tplID := strings.TrimSpace(job.TemplateID); tplID != "" {
			img = "/api/templates/" + url.PathEscape(tplID) + "/poster"
		}
	}
	if img == "" {
		return ""
	}
	if strings.HasPrefix(img, "/") && base != "" {
		return base + img
	}
	return img
}
