package jobs

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/templatespec"
)

// DefaultTemplateID 是模板目录不可用时的内置兜底模板 ID（目录正常加载时由 templates/_index.yaml 决定）。
const DefaultTemplateID = "default-fallback"

var templateIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Template 是模板清单的声明式视图（GET /api/templates 返回项）。
type Template struct {
	ID             string   `json:"id"`
	TemplateHash   string   `json:"template_hash,omitempty"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Tier           string   `json:"tier,omitempty"`
	Status         string   `json:"status,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Aspect         string   `json:"aspect"`
	Width          int      `json:"width"`
	Height         int      `json:"height"`
	FPS            int      `json:"fps"`
	IsDefault      bool     `json:"is_default"`
	DefaultBGM     string   `json:"default_bgm"`
	EditingMode    string   `json:"editing_mode,omitempty"`
	EditingPreset  string   `json:"editing_preset,omitempty"`
	IsMontage      bool     `json:"is_montage"`
	CalloutEnabled bool     `json:"callout_enabled"`
	IsPremium      bool     `json:"is_premium"`
	ExtraCredits   int      `json:"extra_credits"`
	HasSample      bool     `json:"has_sample,omitempty"`
	SampleURL      string   `json:"sample_url,omitempty"`
	PosterURL      string   `json:"poster_url,omitempty"`
}

func templateFromSpec(sp templatespec.Spec) Template {
	isMontage := sp.Editing.Mode == templatespec.EditingModeMontage
	var tags []string
	if len(sp.Tags) > 0 {
		tags = append([]string(nil), sp.Tags...)
	}
	return Template{
		ID:             sp.ID,
		TemplateHash:   sp.TemplateHash,
		Name:           sp.Name,
		Description:    sp.Description,
		Tier:           sp.Tier,
		Status:         sp.Status,
		Tags:           tags,
		Aspect:         sp.Aspect(),
		Width:          sp.Canvas.Width,
		Height:         sp.Canvas.Height,
		FPS:            sp.Canvas.FPS,
		IsDefault:      sp.IsDefault,
		DefaultBGM:     sp.DefaultBGM(),
		EditingMode:    sp.Editing.Mode,
		EditingPreset:  sp.Editing.Preset,
		IsMontage:      isMontage,
		CalloutEnabled: sp.Callout.Enabled,
		IsPremium:      sp.IsPremium(),
		ExtraCredits:   sp.ExtraCredits,
	}
}

func fallbackTemplate() Template {
	return Template{
		ID:            DefaultTemplateID,
		Name:          "电影级战斗混剪 (16:9)",
		Description:   "内置默认模板（未加载到模板目录）",
		Tier:          templatespec.TierFree,
		Status:        templatespec.StatusGA,
		Aspect:        "16:9",
		Width:         1920,
		Height:        1080,
		FPS:           60,
		IsDefault:     true,
		EditingMode:   templatespec.EditingModeMontage,
		EditingPreset: templatespec.EditingPresetCinemaMontage,
		IsMontage:     true,
	}
}

// TemplatesDirFromEnv 返回模板清单目录，未配置时默认 /templates。
func TemplatesDirFromEnv() string {
	if v := strings.TrimSpace(os.Getenv("TEMPLATES_DIR")); v != "" {
		return v
	}
	return "/templates"
}

// LoadTemplates 通过 internal/templatespec 加载并校验 <dir> 下的所有有效可见模板。
// 目录不存在或无有效模板时返回内置兜底项，loaded=false。
func LoadTemplates(dir string) (templates []Template, defaultID string, loaded bool) {
	snap, err := templatespec.LoadDir(dir)
	if err != nil {
		fb := fallbackTemplate()
		return []Template{fb}, fb.ID, false
	}
	visible := snap.ListVisible()
	if len(visible) == 0 {
		fb := fallbackTemplate()
		return []Template{fb}, fb.ID, false
	}
	out := make([]Template, 0, len(visible))
	for _, sp := range visible {
		out = append(out, templateFromSpec(sp))
	}
	return out, snap.DefaultTemplateID, true
}

func hasTemplate(templates []Template, id string) bool {
	for _, t := range templates {
		if t.ID == id {
			return true
		}
	}
	return false
}

func (s *Server) templatesDir() string {
	if strings.TrimSpace(s.TemplatesDir) != "" {
		return s.TemplatesDir
	}
	return TemplatesDirFromEnv()
}

// templateRegistry 返回与当前 s.TemplatesDir 绑定的带逐文件指纹缓存的模板注册表。
func (s *Server) templateRegistry() *templatespec.Registry {
	dir := s.templatesDir()
	s.templatesMu.Lock()
	defer s.templatesMu.Unlock()
	if s.templatesReg == nil || s.templatesRegDir != dir {
		s.templatesReg = templatespec.NewRegistry(dir)
		s.templatesRegDir = dir
	}
	return s.templatesReg
}

// templateSnapshot 返回最新的不可变模板快照（含逐文件指纹自动失效）。
func (s *Server) templateSnapshot() (*templatespec.Snapshot, error) {
	return s.templateRegistry().Snapshot()
}

// WirePolicyTemplates 将模板目录（internal/templatespec）的 tier/extra_credits 实时绑定到计费引擎，
// 彻底取代计费层硬编码模板 ID。
func (s *Server) WirePolicyTemplates(engine *billing.PolicyEngine) {
	if engine == nil {
		return
	}
	engine.SetTemplatePricingLookup(
		func(templateID string) (billing.TemplatePricing, bool) {
			snap, err := s.templateSnapshot()
			if err != nil {
				return billing.TemplatePricing{}, false
			}
			sp, ok := snap.Get(templateID)
			if !ok {
				return billing.TemplatePricing{}, false
			}
			return billing.TemplatePricing{
				IsPremium:    sp.IsPremium(),
				ExtraCredits: sp.ExtraCredits,
			}, true
		},
		func() []string {
			snap, err := s.templateSnapshot()
			if err != nil {
				return []string{}
			}
			return snap.PremiumIDs()
		},
	)
}

// hasRenderableTemplate 检查模板 ID 是否可渲染（包含 experimental/hidden，用于兼容历史克隆与重剪）。
func (s *Server) hasRenderableTemplate(id string) (exists bool, loaded bool) {
	snap, err := s.templateSnapshot()
	if err != nil {
		return false, false
	}
	_, ok := snap.Get(id)
	return ok, true
}

// templates 返回当前请求应看到的可见模板清单（Picker 用），按逐文件指纹缓存并合并计费开关与样片探测。
func (s *Server) templates() ([]Template, string, bool) {
	snap, err := s.templateSnapshot()
	var list []Template
	var defaultID string
	var loaded bool
	if err != nil {
		fb := fallbackTemplate()
		list = []Template{fb}
		defaultID = fb.ID
		loaded = false
	} else {
		visible := snap.ListVisible()
		if len(visible) == 0 {
			fb := fallbackTemplate()
			list = []Template{fb}
			defaultID = fb.ID
			loaded = false
		} else {
			list = make([]Template, 0, len(visible))
			for _, sp := range visible {
				list = append(list, templateFromSpec(sp))
			}
			defaultID = snap.DefaultTemplateID
			loaded = true
		}
	}

	engine := s.PolicyEngine
	if engine == nil {
		engine = billing.NewPolicyEngine(billing.DefaultPricingConfig())
		s.WirePolicyTemplates(engine)
	}
	for i := range list {
		tp := engine.ResolveTemplatePricing(list[i].ID)
		list[i].IsPremium = tp.IsPremium
		list[i].ExtraCredits = tp.ExtraCredits
		if !tp.IsPremium {
			list[i].Tier = templatespec.TierFree
		}
	}
	if s.Store != nil && s.Store.DataDir() != "" {
		samplesDir := filepath.Join(s.Store.DataDir(), "samples")
		for i := range list {
			id := list[i].ID
			if info, statErr := os.Stat(filepath.Join(samplesDir, id+".mp4")); statErr == nil && !info.IsDir() && info.Size() > 0 {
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
