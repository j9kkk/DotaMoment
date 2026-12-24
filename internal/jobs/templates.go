package jobs

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/j9kkk/dotamoment/internal/billing"
)

// DefaultTemplateID 是模板目录不可用时的内置兜底模板，也是 jobs.template_id 的库级默认值。
const DefaultTemplateID = "cinema-combat-16x9"

var templateIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Template 是模板清单的声明式视图（GET /api/templates 返回项）。
type Template struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	Aspect         string `json:"aspect"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	FPS            int    `json:"fps"`
	IsDefault      bool   `json:"is_default"`
	DefaultBGM     string `json:"default_bgm"`
	EditingMode    string `json:"editing_mode,omitempty"`
	IsMontage      bool   `json:"is_montage"`
	CalloutEnabled bool   `json:"callout_enabled"`
	IsPremium      bool   `json:"is_premium"`
	ExtraCredits   int    `json:"extra_credits"`
	HasSample      bool   `json:"has_sample,omitempty"`
	SampleURL      string `json:"sample_url,omitempty"`
	PosterURL      string `json:"poster_url,omitempty"`
}

type templateAudioFile struct {
	BGMFile string `yaml:"bgm_file"`
}

type templateEditingFile struct {
	Mode string `yaml:"mode"`
}

type templateCalloutFile struct {
	Enabled bool `yaml:"enabled"`
}

type templateFile struct {
	ID          string              `yaml:"id"`
	Name        string              `yaml:"name"`
	Description string              `yaml:"description"`
	Aspect      string              `yaml:"aspect"`
	Width       int                 `yaml:"width"`
	Height      int                 `yaml:"height"`
	FPS         int                 `yaml:"fps"`
	IsDefault   bool                `yaml:"is_default"`
	DefaultBGM  string              `yaml:"default_bgm"`
	Audio       templateAudioFile   `yaml:"audio"`
	Editing     templateEditingFile `yaml:"editing"`
	Callout     templateCalloutFile `yaml:"callout"`
}

func normalizeTemplateBGM(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.ContainsAny(s, `/\`) {
		s = filepath.Base(strings.ReplaceAll(s, `\`, "/"))
	}
	if strings.HasSuffix(strings.ToLower(s), ".mp3") {
		s = s[:len(s)-4]
	}
	return strings.TrimSpace(s)
}

func fallbackTemplate() Template {
	return Template{
		ID:          DefaultTemplateID,
		Name:        "电影级战斗混剪 (16:9)",
		Description: "内置默认模板（未加载到模板目录）",
		Aspect:      "16:9",
		Width:       1920,
		Height:      1080,
		FPS:         60,
		IsDefault:   true,
		EditingMode: "cinema_montage",
		IsMontage:   true,
	}
}

// TemplatesDirFromEnv 返回模板清单目录，未配置时默认 /templates。
func TemplatesDirFromEnv() string {
	if v := strings.TrimSpace(os.Getenv("TEMPLATES_DIR")); v != "" {
		return v
	}
	return "/templates"
}

// LoadTemplates 实时扫描 <dir>/*/template.yaml。
// 目录不存在或没有任何有效模板时返回内置兜底项，loaded=false。
func LoadTemplates(dir string) (templates []Template, defaultID string, loaded bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		fb := fallbackTemplate()
		return []Template{fb}, fb.ID, false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirName := entry.Name()
		raw, err := os.ReadFile(filepath.Join(dir, dirName, "template.yaml"))
		if err != nil {
			continue
		}
		var tf templateFile
		if err := yaml.Unmarshal(raw, &tf); err != nil {
			continue
		}
		// id 必须与目录名一致且符合命名规则，避免清单与实际模板目录错位。
		if tf.ID != dirName || !templateIDRe.MatchString(tf.ID) {
			continue
		}
		if tf.Aspect != "16:9" && tf.Aspect != "9:16" {
			continue
		}
		if tf.Width <= 0 || tf.Height <= 0 || tf.FPS <= 0 {
			continue
		}
		name := strings.TrimSpace(tf.Name)
		if name == "" {
			name = tf.ID
		}
		defaultBGM := normalizeTemplateBGM(tf.DefaultBGM)
		if defaultBGM == "" {
			defaultBGM = normalizeTemplateBGM(tf.Audio.BGMFile)
		}
		editingMode := strings.ToLower(strings.TrimSpace(tf.Editing.Mode))
		isMontage := editingMode == "cinema_montage" || editingMode == "combat_fast"
		templates = append(templates, Template{
			ID:             tf.ID,
			Name:           name,
			Description:    strings.TrimSpace(tf.Description),
			Aspect:         tf.Aspect,
			Width:          tf.Width,
			Height:         tf.Height,
			FPS:            tf.FPS,
			IsDefault:      tf.IsDefault,
			DefaultBGM:     defaultBGM,
			EditingMode:    editingMode,
			IsMontage:      isMontage,
			CalloutEnabled: tf.Callout.Enabled,
		})
	}
	if len(templates) == 0 {
		fb := fallbackTemplate()
		return []Template{fb}, fb.ID, false
	}
	// is_default:true 排首位，其余按 id 升序。
	sort.SliceStable(templates, func(i, j int) bool {
		if templates[i].IsDefault != templates[j].IsDefault {
			return templates[i].IsDefault
		}
		return templates[i].ID < templates[j].ID
	})
	return templates, templates[0].ID, true
}

func hasTemplate(templates []Template, id string) bool {
	for _, t := range templates {
		if t.ID == id {
			return true
		}
	}
	return false
}

// templates 返回当前请求应看到的模板清单（每次调用实时扫描磁盘，并探测 /data/samples 样片）。
func (s *Server) templates() ([]Template, string, bool) {
	dir := s.TemplatesDir
	if dir == "" {
		dir = TemplatesDirFromEnv()
	}
	list, defaultID, loaded := LoadTemplates(dir)
	engine := s.PolicyEngine
	if engine == nil {
		engine = billing.NewPolicyEngine(billing.DefaultPricingConfig())
	}
	premCredits := engine.Pricing().PremiumTemplateCredits
	for i := range list {
		if engine.IsPremiumTemplate(list[i].ID) {
			list[i].IsPremium = true
			list[i].ExtraCredits = premCredits
		}
	}
	if s.Store != nil && s.Store.DataDir() != "" {
		samplesDir := filepath.Join(s.Store.DataDir(), "samples")
		for i := range list {
			id := list[i].ID
			if info, err := os.Stat(filepath.Join(samplesDir, id+".mp4")); err == nil && !info.IsDir() && info.Size() > 0 {
				list[i].HasSample = true
				list[i].SampleURL = "/api/templates/" + id + "/sample"
				if pInfo, pErr := os.Stat(filepath.Join(samplesDir, id+".jpg")); pErr == nil && !pInfo.IsDir() && pInfo.Size() > 0 {
					list[i].PosterURL = "/api/templates/" + id + "/poster"
				}
			}
		}
	}
	return list, defaultID, loaded
}
