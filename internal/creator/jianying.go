package creator

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
)

const (
	JianyingModeFull = "full"
	JianyingModeMeta = "meta"

	jianyingDraftPathPlaceholder  = "##_draftpath_placeholder_0E685133-18CE-45ED-8CB8-2904A212EC80##"
	jianyingTitleMaxDurationUS    = int64(3_000_000) // 每段高光标题字幕默认显示前 3 秒
	jianyingSummaryDelayUS        = int64(400_000)   // 战况解说轨默认延迟 0.4 秒入场
	jianyingSummaryMaxDurationUS  = int64(3_500_000) // 战况解说轨默认显示 3.5 秒
	jianyingDefaultClipDurSec     = 5.0
)

var clipFileNameRe = regexp.MustCompile(`^clip-\d{2,3}\.mp4$`)

// DraftClipFile 描述扫描到的本地干净母带片段文件。
type DraftClipFile struct {
	Name string
	Path string
	Size int64
}

// ScanClipsForDraft 在写响应头之前预扫描本地母带目录（严格校验 ^clip-\d{2,3}\.mp4$ 与体积上限）。
func ScanClipsForDraft(clipsDir string, maxBundleBytes int64) (files []DraftClipFile, totalBytes int64, includeMedia bool, note string) {
	if maxBundleBytes <= 0 {
		maxBundleBytes = DefaultMaxBundleBytes
	}
	dir := strings.TrimSpace(clipsDir)
	if dir == "" {
		return nil, 0, false, "未配置本地干净母带目录，本次导出为纯工程元数据模式；请下载成片或重新录制后导入剪映。"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, false, "本地干净母带文件已过期清理或不可访问，本次自动降级为纯工程元数据模式；可下载成片或重新录制。"
	}

	matched := make([]DraftClipFile, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !clipFileNameRe.MatchString(name) {
			continue
		}
		// 拒绝符号链接，防止路径穿越读取目录外文件
		if !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
			continue
		}
		fullPath := filepath.Join(dir, name)
		matched = append(matched, DraftClipFile{
			Name: name,
			Path: fullPath,
			Size: info.Size(),
		})
	}
	if len(matched) == 0 {
		return nil, 0, false, "本地干净母带目录为空（可能已超过保留期被清理），本次自动降级为纯工程元数据模式；可下载成片或重新录制。"
	}

	sort.Slice(matched, func(i, j int) bool {
		return matched[i].Name < matched[j].Name
	})

	for _, f := range matched {
		totalBytes += f.Size
	}
	if totalBytes <= 0 || totalBytes > maxBundleBytes {
		actualMiB := float64(totalBytes) / (1024 * 1024)
		limitMiB := float64(maxBundleBytes) / (1024 * 1024)
		return nil, totalBytes, false, fmt.Sprintf(
			"本地干净母带总大小 %.1f MiB 超过单包上限 %.0f MiB，本次自动降级为纯工程元数据模式；请下载成片或单独拷贝母带至 clips/ 目录。",
			actualMiB, limitMiB,
		)
	}

	return matched, totalBytes, true, fmt.Sprintf(
		"本次草稿包已附带 %d 个本地干净母带片段（共 %.1f MiB），解压后可直接打开剪映二次精剪。",
		len(matched), float64(totalBytes)/(1024*1024),
	)
}

type jianyingTimeRange struct {
	Start    int64 `json:"start"`
	Duration int64 `json:"duration"`
}

type jianyingCanvasConfig struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Ratio  string `json:"ratio"`
}

type jianyingVideoMaterial struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	MaterialName string `json:"material_name"`
	Path         string `json:"path"`
	Duration     int64  `json:"duration"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
}

type jianyingTextMaterial struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Content string `json:"content"`
}

type jianyingAudioMaterial struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Path string `json:"path"`
}

type jianyingMaterials struct {
	Videos []jianyingVideoMaterial `json:"videos"`
	Texts  []jianyingTextMaterial  `json:"texts"`
	Audios []jianyingAudioMaterial `json:"audios"`
}

type jianyingSegment struct {
	ID              string            `json:"id"`
	MaterialID      string            `json:"material_id"`
	SourceTimeRange jianyingTimeRange `json:"source_timerange"`
	TargetTimeRange jianyingTimeRange `json:"target_timerange"`
	Speed           float64           `json:"speed"`
	Volume          float64           `json:"volume"`
}

type jianyingTrack struct {
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Name     string            `json:"name,omitempty"`
	Segments []jianyingSegment `json:"segments"`
}

// jianyingKeyEventMarker 记录单条高光关键事件在剪映时间轴中的微秒级打点与中文描述。
type jianyingKeyEventMarker struct {
	ClipID       string `json:"clip_id"`
	TimeUS       int64  `json:"time_us"`
	ClipOffsetUS int64  `json:"clip_offset_us"`
	Type         string `json:"type"`
	Role         string `json:"role,omitempty"`
	Description  string `json:"description"`
}

type jianyingDraftContent struct {
	ID           string                   `json:"id"`
	Name         string                   `json:"name"`
	FPS          int                      `json:"fps"`
	Duration     int64                    `json:"duration"`
	CanvasConfig jianyingCanvasConfig     `json:"canvas_config"`
	Materials    jianyingMaterials        `json:"materials"`
	Tracks       []jianyingTrack          `json:"tracks"`
	KeyEvents    []jianyingKeyEventMarker `json:"key_events,omitempty"`
}

type jianyingDraftMetaInfo struct {
	DraftID            string `json:"draft_id"`
	DraftName          string `json:"draft_name"`
	DraftFoldPath      string `json:"draft_fold_path"`
	DraftRootPath      string `json:"draft_root_path"`
	TmDraftCreate      int64  `json:"tm_draft_create"`
	TmDraftModified    int64  `json:"tm_draft_modified"`
	TmDuration         int64  `json:"tm_duration"`
	DraftMediaIncluded bool   `json:"draft_media_included"`
}

// WriteJianyingDraftZip 流式向 w 写入合法剪映 Pro 草稿 .zip（本地 .mp4 使用 zip.Store 零重压）。
func WriteJianyingDraftZip(
	w io.Writer,
	job *JobSnapshot,
	includeMedia bool,
	mediaFiles []DraftClipFile,
	mediaNote string,
	now time.Time,
) error {
	if job == nil {
		job = &JobSnapshot{}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	safeID := sanitizeJobID(job.JobID)
	rootDir := fmt.Sprintf("DotaMoment_%s_JianYing", safeID)
	width, height, ratio := resolveDraftCanvas(job)
	fps := job.FPS
	if fps <= 0 {
		fps = 60
	}

	content, meta := buildJianyingDraftDocs(job, safeID, rootDir, width, height, ratio, fps, includeMedia, mediaFiles, now)
	readme := buildJianyingReadme(job, rootDir, width, height, fps, includeMedia, mediaNote)

	contentBytes, err := json.MarshalIndent(content, "", "  ")
	if err != nil {
		return fmt.Errorf("creator: marshal draft_content.json: %w", err)
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("creator: marshal draft_meta_info.json: %w", err)
	}

	zw := zip.NewWriter(w)

	if err := writeZipBytes(zw, rootDir+"/draft_content.json", contentBytes, now); err != nil {
		_ = zw.Close()
		return err
	}
	if err := writeZipBytes(zw, rootDir+"/draft_meta_info.json", metaBytes, now); err != nil {
		_ = zw.Close()
		return err
	}
	if err := writeZipBytes(zw, rootDir+"/README.txt", []byte(readme), now); err != nil {
		_ = zw.Close()
		return err
	}

	if includeMedia {
		for _, f := range mediaFiles {
			if err := writeZipStoredFile(zw, rootDir+"/clips/"+f.Name, f.Path, now); err != nil {
				_ = zw.Close()
				return err
			}
		}
	}

	return zw.Close()
}

func buildJianyingDraftDocs(
	job *JobSnapshot,
	safeID, rootDir string,
	width, height int,
	ratio string,
	fps int,
	includeMedia bool,
	mediaFiles []DraftClipFile,
	now time.Time,
) (jianyingDraftContent, jianyingDraftMetaInfo) {
	draftID := "dm-draft-" + safeID
	heroCN := resolveHeroDisplay(job)
	draftName := fmt.Sprintf("DotaMoment_%s_%d", heroCN, job.MatchID)

	clips := job.Clips
	if len(clips) == 0 && len(mediaFiles) > 0 {
		clips = make([]ClipSnapshot, len(mediaFiles))
		for i := range mediaFiles {
			clips[i] = ClipSnapshot{
				ID:       fmt.Sprintf("clip-%d", i+1),
				Type:     "highlight",
				Label:    "HIGHLIGHT",
				StartSec: float64(i) * jianyingDefaultClipDurSec,
				EndSec:   float64(i+1) * jianyingDefaultClipDurSec,
			}
		}
	}

	videos := make([]jianyingVideoMaterial, 0, len(clips))
	texts := make([]jianyingTextMaterial, 0, len(clips))
	videoSegs := make([]jianyingSegment, 0, len(clips))
	textSegs := make([]jianyingSegment, 0, len(clips))
	var commentarySegs []jianyingSegment
	var keyEventMarkers []jianyingKeyEventMarker

	var cursorUS int64
	for i, c := range clips {
		durSec := c.EndSec - c.StartSec
		if durSec <= 0 || math.IsNaN(durSec) || math.IsInf(durSec, 0) {
			durSec = jianyingDefaultClipDurSec
		}
		durUS := int64(math.Round(durSec * 1_000_000))
		if durUS <= 0 {
			durUS = int64(jianyingDefaultClipDurSec * 1_000_000)
		}

		fileName := fmt.Sprintf("clip-%02d.mp4", i+1)
		if includeMedia && i < len(mediaFiles) {
			fileName = mediaFiles[i].Name
		}

		vidMatID := fmt.Sprintf("vid-mat-%02d", i+1)
		txtMatID := fmt.Sprintf("txt-mat-%02d", i+1)

		videos = append(videos, jianyingVideoMaterial{
			ID:           vidMatID,
			Type:         "video",
			MaterialName: fileName,
			Path:         jianyingDraftPathPlaceholder + "/clips/" + fileName,
			Duration:     durUS,
			Width:        width,
			Height:       height,
		})

		titleText := fmt.Sprintf("%s · %s", resolveClipLabelCN(c), formatMMSS(c.StartSec))
		textPayload, _ := json.Marshal(map[string]any{
			"text": titleText,
			"styles": []map[string]any{
				{
					"fill": map[string]any{
						"content": map[string]any{
							"solid": map[string]any{"color": []float64{1.0, 0.88, 0.35}},
						},
					},
					"size":  12.0,
					"range": []int{0, len([]rune(titleText))},
				},
			},
		})
		texts = append(texts, jianyingTextMaterial{
			ID:      txtMatID,
			Type:    "text",
			Content: string(textPayload),
		})

		videoSegs = append(videoSegs, jianyingSegment{
			ID:              fmt.Sprintf("vid-seg-%02d", i+1),
			MaterialID:      vidMatID,
			SourceTimeRange: jianyingTimeRange{Start: 0, Duration: durUS},
			TargetTimeRange: jianyingTimeRange{Start: cursorUS, Duration: durUS},
			Speed:           1.0,
			Volume:          1.0,
		})

		textDurUS := jianyingTitleMaxDurationUS
		if durUS < textDurUS {
			textDurUS = durUS
		}
		textSegs = append(textSegs, jianyingSegment{
			ID:              fmt.Sprintf("txt-seg-%02d", i+1),
			MaterialID:      txtMatID,
			SourceTimeRange: jianyingTimeRange{Start: 0, Duration: textDurUS},
			TargetTimeRange: jianyingTimeRange{Start: cursorUS, Duration: textDurUS},
			Speed:           1.0,
			Volume:          0,
		})

		// 战况解说轨（下三分之一字幕样式，携带本段 Summary 金句）。
		if summaryText := strings.TrimSpace(c.Summary); summaryText != "" {
			subMatID := fmt.Sprintf("sub-mat-%02d", i+1)
			subPayload, _ := json.Marshal(map[string]any{
				"text":        summaryText,
				"position":    "lower_third",
				"transform_y": -0.78,
				"background": map[string]any{
					"color": []float64{0.05, 0.08, 0.14},
					"alpha": 0.72,
				},
				"styles": []map[string]any{
					{
						"fill": map[string]any{
							"content": map[string]any{
								"solid": map[string]any{"color": []float64{0.97, 0.98, 1.0}},
							},
						},
						"size":  8.5,
						"range": []int{0, len([]rune(summaryText))},
					},
				},
			})
			texts = append(texts, jianyingTextMaterial{
				ID:      subMatID,
				Type:    "text",
				Content: string(subPayload),
			})

			delayUS := jianyingSummaryDelayUS
			if durUS <= delayUS*2 {
				delayUS = 0
			}
			subDurUS := jianyingSummaryMaxDurationUS
			if avail := durUS - delayUS; avail < subDurUS {
				subDurUS = avail
			}
			if subDurUS > 0 {
				commentarySegs = append(commentarySegs, jianyingSegment{
					ID:              fmt.Sprintf("sub-seg-%02d", i+1),
					MaterialID:      subMatID,
					SourceTimeRange: jianyingTimeRange{Start: 0, Duration: subDurUS},
					TargetTimeRange: jianyingTimeRange{Start: cursorUS + delayUS, Duration: subDurUS},
					Speed:           1.0,
					Volume:          0,
				})
			}
		}

		// 嵌入关键高光事件微秒级打点标记（供二次精剪卡点定位）。
		clipIDLabel := strings.TrimSpace(c.ID)
		if clipIDLabel == "" {
			clipIDLabel = fmt.Sprintf("clip-%d", i+1)
		}
		for _, ke := range c.KeyEvents {
			offsetSec := ke.Sec - c.StartSec
			if math.IsNaN(offsetSec) || math.IsInf(offsetSec, 0) || offsetSec < 0 {
				offsetSec = 0
			}
			if offsetSec > durSec {
				offsetSec = durSec
			}
			offsetUS := int64(math.Round(offsetSec * 1_000_000))
			if offsetUS > durUS {
				offsetUS = durUS
			}
			desc := strings.TrimSpace(ke.Desc)
			if desc == "" {
				desc = analyzer.FormatKeyEventDesc(analyzer.KeyEvent{
					Sec:    ke.Sec,
					Type:   ke.Type,
					Target: ke.Target,
					Role:   ke.Role,
					Detail: ke.Detail,
				})
			}
			keyEventMarkers = append(keyEventMarkers, jianyingKeyEventMarker{
				ClipID:       clipIDLabel,
				TimeUS:       cursorUS + offsetUS,
				ClipOffsetUS: offsetUS,
				Type:         ke.Type,
				Role:         ke.Role,
				Description:  desc,
			})
		}

		cursorUS += durUS
	}

	tracks := []jianyingTrack{
		{
			ID:       "track-video-main",
			Type:     "video",
			Segments: videoSegs,
		},
		{
			ID:       "track-text-highlights",
			Type:     "text",
			Segments: textSegs,
		},
	}
	if len(commentarySegs) > 0 {
		tracks = append(tracks, jianyingTrack{
			ID:       "track-text-commentary",
			Type:     "text",
			Name:     "战况解说轨",
			Segments: commentarySegs,
		})
	}
	tracks = append(tracks, jianyingTrack{
		ID:       "track-audio-bgm",
		Type:     "audio",
		Segments: []jianyingSegment{},
	})

	content := jianyingDraftContent{
		ID:       draftID,
		Name:     draftName,
		FPS:      fps,
		Duration: cursorUS,
		CanvasConfig: jianyingCanvasConfig{
			Width:  width,
			Height: height,
			Ratio:  ratio,
		},
		Materials: jianyingMaterials{
			Videos: videos,
			Texts:  texts,
			Audios: []jianyingAudioMaterial{},
		},
		Tracks:    tracks,
		KeyEvents: keyEventMarkers,
	}

	nowUS := now.UTC().UnixMicro()
	meta := jianyingDraftMetaInfo{
		DraftID:            draftID,
		DraftName:          draftName,
		DraftFoldPath:      rootDir,
		DraftRootPath:      "",
		TmDraftCreate:      nowUS,
		TmDraftModified:    nowUS,
		TmDuration:         cursorUS,
		DraftMediaIncluded: includeMedia,
	}
	return content, meta
}

func buildJianyingReadme(job *JobSnapshot, rootDir string, width, height, fps int, includeMedia bool, mediaNote string) string {
	heroCN := resolveHeroDisplay(job)
	var b strings.Builder
	b.WriteString("DotaMoment 剪映专业版（JianyingPro）草稿包导入指南\n")
	b.WriteString("================================================\n\n")
	b.WriteString(fmt.Sprintf("任务 ID：%s\n", job.JobID))
	b.WriteString(fmt.Sprintf("对局 ID：%d\n", job.MatchID))
	b.WriteString(fmt.Sprintf("英雄 / KDA：%s（%d/%d/%d）\n", heroCN, job.Kills, job.Deaths, job.Assists))
	b.WriteString(fmt.Sprintf("工程画布：%dx%d @ %dfps\n", width, height, fps))
	b.WriteString(fmt.Sprintf("高光片段数：%d\n", len(job.Clips)))
	if includeMedia {
		b.WriteString("本地干净母带：已包含在 clips/ 目录\n\n")
	} else {
		b.WriteString("本地干净母带：未包含（纯工程元数据模式）\n\n")
	}
	if strings.TrimSpace(mediaNote) != "" {
		b.WriteString("素材说明：\n" + strings.TrimSpace(mediaNote) + "\n\n")
	}
	b.WriteString("导入步骤：\n")
	b.WriteString(fmt.Sprintf("1. 将压缩包完整解压，得到文件夹 %s/。\n", rootDir))
	b.WriteString("2. 将该文件夹复制到剪映专业版草稿目录 JianyingPro Drafts 下：\n")
	b.WriteString("   - Windows 默认路径：C:\\Users\\<用户名>\\AppData\\Local\\JianyingPro\\User Data\\Projects\\com.lveditor.draft\\\n")
	b.WriteString("   - macOS 默认路径：~/Movies/JianyingPro/User Data/Projects/com.lveditor.draft/\n")
	b.WriteString("3. 重启或刷新剪映专业版，即可在首页草稿列表中打开二次精剪（已预置视频轨、高光中文标题字幕轨、战况解说字幕轨（如有摘要）、关键事件微秒打点与空 BGM 音频轨）。\n")
	if !includeMedia {
		b.WriteString("4. 如提示素材离线，请先在 DotaMoment 成片库下载成片视频，或重新录制以生成本地干净母带后再导入。\n")
	}
	return b.String()
}

func resolveDraftCanvas(job *JobSnapshot) (width, height int, ratio string) {
	if job.Width > 0 && job.Height > 0 {
		if job.Height > job.Width {
			return job.Width, job.Height, "9:16"
		}
		return job.Width, job.Height, "16:9"
	}
	if strings.TrimSpace(job.Aspect) == "9:16" {
		return 1080, 1920, "9:16"
	}
	return 1920, 1080, "16:9"
}

func sanitizeJobID(jobID string) string {
	id := strings.TrimSpace(jobID)
	if id == "" {
		return "job"
	}
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "job"
	}
	return b.String()
}

func writeZipBytes(zw *zip.Writer, name string, data []byte, modTime time.Time) error {
	hdr := &zip.FileHeader{
		Name:     name,
		Method:   zip.Deflate,
		Modified: modTime,
	}
	fw, err := zw.CreateHeader(hdr)
	if err != nil {
		return fmt.Errorf("creator: create zip entry %s: %w", name, err)
	}
	if _, err := fw.Write(data); err != nil {
		return fmt.Errorf("creator: write zip entry %s: %w", name, err)
	}
	return nil
}

func writeZipStoredFile(zw *zip.Writer, name, diskPath string, modTime time.Time) error {
	f, err := os.Open(diskPath)
	if err != nil {
		return fmt.Errorf("creator: open clip %s: %w", name, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("creator: stat clip %s: %w", name, err)
	}
	hdr := &zip.FileHeader{
		Name:     name,
		Method:   zip.Store, // 零重压直存 MP4，避免无谓 CPU 消耗
		Modified: modTime,
	}
	hdr.UncompressedSize64 = uint64(info.Size())

	fw, err := zw.CreateHeader(hdr)
	if err != nil {
		return fmt.Errorf("creator: create stored entry %s: %w", name, err)
	}
	if _, err := io.Copy(fw, f); err != nil {
		return fmt.Errorf("creator: copy clip %s: %w", name, err)
	}
	return nil
}
