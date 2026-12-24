package jobs

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
)

// RecapHeroItem 表示创作者高光生涯中的本命英雄统计项。
type RecapHeroItem struct {
	HeroName string  `json:"hero_name"`
	HeroCN   string  `json:"hero_cn"`
	Count    int     `json:"count"`
	Wins     int     `json:"wins"`
	AvgKills float64 `json:"avg_kills"`
}

// RecapClipItem 表示创作者高光生涯中的高分名场面项。
type RecapClipItem struct {
	JobID     string    `json:"job_id"`
	MatchID   int64     `json:"match_id"`
	HeroCN    string    `json:"hero_cn"`
	LabelCN   string    `json:"label_cn"`
	Summary   string    `json:"summary,omitempty"`
	Score     int       `json:"score"`
	CreatedAt time.Time `json:"created_at"`
}

// RecapFavoriteTemplate 表示创作者最常使用的模板统计。
type RecapFavoriteTemplate struct {
	TemplateID string `json:"template_id"`
	Count      int    `json:"count"`
}

// RecapWeeklyTrendItem 表示创作者按 ISO 周聚合的产出趋势点。
type RecapWeeklyTrendItem struct {
	Week string `json:"week"`
	Jobs int    `json:"jobs"`
}

// CreatorRecap 是 GET /api/me/recap 的冻结响应结构。
type CreatorRecap struct {
	Days             int                    `json:"days"`
	TotalJobs        int                    `json:"total_jobs"`
	DoneJobs         int                    `json:"done_jobs"`
	TotalClips       int                    `json:"total_clips"`
	TotalViews       int                    `json:"total_views"`
	TotalLikes       int                    `json:"total_likes"`
	TopHeroes        []RecapHeroItem        `json:"top_heroes"`
	TopClips         []RecapClipItem        `json:"top_clips"`
	FavoriteTemplate *RecapFavoriteTemplate `json:"favorite_template,omitempty"`
	WeeklyTrend      []RecapWeeklyTrendItem `json:"weekly_trend"`
}

// GetCreatorRecap 按用户（ownerKey 为空时聚合全库，供开放模式使用）与时间窗口聚合创作者高光生涯。
func (s *Store) GetCreatorRecap(ownerKey string, days int, now time.Time) (*CreatorRecap, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if days < 0 {
		days = 30
	}
	if days > 365 {
		days = 365
	}

	var (
		conds []string
		args  []any
	)
	if uid := strings.TrimSpace(ownerKey); uid != "" {
		conds = append(conds, "user_id = ?")
		args = append(args, uid)
	}
	if days > 0 {
		cutoff := now.UTC().AddDate(0, 0, -days).Unix()
		conds = append(conds, "created_at >= ?")
		args = append(args, cutoff)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	rows, err := s.db.Query(
		`SELECT `+jobColumns+` FROM jobs`+where+` ORDER BY created_at DESC, rowid DESC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	list := make([]*Job, 0)
	for rows.Next() {
		j, serr := scanJob(rows)
		if serr != nil {
			_ = rows.Close()
			return nil, serr
		}
		list = append(list, j)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	recap := &CreatorRecap{
		Days:        days,
		TotalJobs:   len(list),
		TopHeroes:   make([]RecapHeroItem, 0),
		TopClips:    make([]RecapClipItem, 0),
		WeeklyTrend: make([]RecapWeeklyTrendItem, 0),
	}

	type heroAcc struct {
		heroName   string
		heroCN     string
		count      int
		wins       int
		totalKills int
	}
	heroes := make(map[string]*heroAcc)
	tplCounts := make(map[string]int)
	weekCounts := make(map[string]int)
	allClips := make([]RecapClipItem, 0)

	for _, j := range list {
		if j == nil {
			continue
		}
		if j.TemplateID != "" {
			tplCounts[j.TemplateID]++
		}
		year, week := j.CreatedAt.In(beijingLoc).ISOWeek()
		weekKey := fmt.Sprintf("%04d-W%02d", year, week)
		weekCounts[weekKey]++

		if j.Status != StatusDone {
			continue
		}
		recap.DoneJobs++
		recap.TotalViews += j.ViewCount
		recap.TotalLikes += j.LikeCount

		if h := j.Highlights; h != nil {
			recap.TotalClips += len(h.Clips)
			hName := strings.TrimSpace(h.HeroName)
			hCN := strings.TrimSpace(h.HeroCN)
			if hName != "" || hCN != "" {
				key := hName
				if key == "" {
					key = hCN
				}
				acc, ok := heroes[key]
				if !ok {
					acc = &heroAcc{heroName: hName, heroCN: hCN}
					heroes[key] = acc
				}
				if acc.heroCN == "" && hCN != "" {
					acc.heroCN = hCN
				}
				acc.count++
				acc.totalKills += h.Kills
				if h.Win != nil && *h.Win {
					acc.wins++
				}
			}

			for _, c := range h.Clips {
				lbl := strings.TrimSpace(c.LabelCN)
				if lbl == "" {
					if c.Type != "" {
						lbl = analyzer.ClipLabelCN(c.Type)
					} else {
						lbl = analyzer.ClipLabelCN(c.Label)
					}
				}
				heroDisplay := hCN
				if heroDisplay == "" {
					heroDisplay = hName
				}
				allClips = append(allClips, RecapClipItem{
					JobID:     j.ID,
					MatchID:   j.MatchID,
					HeroCN:    heroDisplay,
					LabelCN:   lbl,
					Summary:   strings.TrimSpace(c.Summary),
					Score:     c.Score,
					CreatedAt: j.CreatedAt.UTC(),
				})
			}
		}
	}

	heroList := make([]RecapHeroItem, 0, len(heroes))
	for _, acc := range heroes {
		avgKills := 0.0
		if acc.count > 0 {
			avgKills = math.Round((float64(acc.totalKills)/float64(acc.count))*10) / 10
		}
		heroList = append(heroList, RecapHeroItem{
			HeroName: acc.heroName,
			HeroCN:   acc.heroCN,
			Count:    acc.count,
			Wins:     acc.wins,
			AvgKills: avgKills,
		})
	}
	sort.Slice(heroList, func(i, j int) bool {
		if heroList[i].Count != heroList[j].Count {
			return heroList[i].Count > heroList[j].Count
		}
		if heroList[i].Wins != heroList[j].Wins {
			return heroList[i].Wins > heroList[j].Wins
		}
		if heroList[i].AvgKills != heroList[j].AvgKills {
			return heroList[i].AvgKills > heroList[j].AvgKills
		}
		return heroList[i].HeroName < heroList[j].HeroName
	})
	if len(heroList) > 5 {
		heroList = heroList[:5]
	}
	recap.TopHeroes = heroList

	sort.Slice(allClips, func(i, j int) bool {
		if allClips[i].Score != allClips[j].Score {
			return allClips[i].Score > allClips[j].Score
		}
		return allClips[i].CreatedAt.After(allClips[j].CreatedAt)
	})
	if len(allClips) > 5 {
		allClips = allClips[:5]
	}
	recap.TopClips = allClips

	var favTpl string
	var favCnt int
	for tpl, cnt := range tplCounts {
		if cnt > favCnt || (cnt == favCnt && tpl < favTpl) {
			favTpl = tpl
			favCnt = cnt
		}
	}
	if favCnt > 0 {
		recap.FavoriteTemplate = &RecapFavoriteTemplate{
			TemplateID: favTpl,
			Count:      favCnt,
		}
	}

	weekKeys := make([]string, 0, len(weekCounts))
	for k := range weekCounts {
		weekKeys = append(weekKeys, k)
	}
	sort.Strings(weekKeys)
	if len(weekKeys) > 12 {
		weekKeys = weekKeys[len(weekKeys)-12:]
	}
	trend := make([]RecapWeeklyTrendItem, 0, len(weekKeys))
	for _, k := range weekKeys {
		trend = append(trend, RecapWeeklyTrendItem{
			Week: k,
			Jobs: weekCounts[k],
		})
	}
	recap.WeeklyTrend = trend

	return recap, nil
}

func (s *Server) handleGetCreatorRecap(w http.ResponseWriter, r *http.Request) {
	id := auth.IdentityFromContext(r.Context())
	var ownerKey string
	if s.AuthEnabled {
		if !id.Authenticated || id.User == nil || strings.TrimSpace(id.User.ID) == "" {
			writeJSON(w, http.StatusUnauthorized, billing.APIError{
				Error: "请先登录查看高光生涯",
				Code:  "UNAUTHORIZED",
			})
			return
		}
		ownerKey = strings.TrimSpace(id.User.ID)
	} else if id.Authenticated && id.User != nil && strings.TrimSpace(id.User.ID) != "" {
		ownerKey = strings.TrimSpace(id.User.ID)
	}

	days := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			days = v
		}
	}

	recap, err := s.Store.GetCreatorRecap(ownerKey, days, time.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "查询创作者高光生涯失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, recap)
}
