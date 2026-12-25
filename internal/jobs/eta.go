package jobs

import (
	"container/heap"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/billing"
)

// QueueInfo 是附加在活跃任务（analyzing / ready_to_render / rendering）上的实时排队位次与预估耗时信息。
type QueueInfo struct {
	AheadRendering       int    `json:"ahead_rendering"`
	AheadQueued          int    `json:"ahead_queued"`
	AheadAnalyzing       int    `json:"ahead_analyzing"`
	AheadTotal           int    `json:"ahead_total"`
	QueueTotal           int    `json:"queue_total"`
	AnalyzeQueuePosition int    `json:"analyze_queue_position,omitempty"`
	ActiveWorkers        int    `json:"active_workers"`
	WorkerOnline         bool   `json:"worker_online"`
	ETAStartSec          int    `json:"eta_start_sec"`
	ETADoneSec           int    `json:"eta_done_sec"`
	IsMasterReuse        bool   `json:"is_master_reuse"`
	PriorityTier         string `json:"priority_tier"` // "vip" | "standard" | "guest"
	MayBePreempted       bool   `json:"may_be_preempted"`
}

// JobTimingSample 是历史已完成任务的阶段耗时样本（用于滚动中位数计算）。
type JobTimingSample struct {
	TemplateID      string
	MasterReused    bool
	CreatedAt       int64
	ReadyAt         int64
	RenderStartedAt int64
	FinishedAt      int64
}

// ActiveQueueJob 是活跃任务（analyzing / ready_to_render / rendering）的轻量快照，用于排队与 ETA 模拟。
type ActiveQueueJob struct {
	ID              string
	MatchID         int64
	Steam32ID       int64
	TemplateID      string
	Priority        int
	Status          string
	Stage           string
	Progress        int
	MasterReused    bool
	ClipCount       int
	ClipTotalSec    float64
	CreatedAt       int64
	ReadyAt         int64
	RenderStartedAt int64
	UpdatedAt       int64
	RowID           int64
}

type etaBaselines struct {
	updatedAt          time.Time
	avgAnalyzeSec      int
	avgColdRenderSec   int
	avgReuseStandard   int
	avgReuseMontageSec int
}

const (
	defaultAnalyzeSec       = 25
	defaultColdRenderSec    = 210
	defaultReuseStandardSec = 30
	defaultReuseMontageSec  = 65
	etaBaselineTTL          = 15 * time.Second
)

// ETACalculator 基于历史滑动中位数 + 多 Worker 最小堆模拟，计算实时排队位置与等待时间预估。
type ETACalculator struct {
	store          *Store
	masterTapeProb func(matchID, steam32ID int64) bool

	mu               sync.Mutex
	baseline         etaBaselines
	templatesDir     string
	montageByID      map[string]bool
	montageLoaded    bool
	montageUpdatedAt time.Time
}

// NewETACalculator 构造队列 ETA 计算器。
func NewETACalculator(store *Store) *ETACalculator {
	return &ETACalculator{store: store}
}

// SetMasterTapeProbe 注入统一的母带可用性探针（覆盖 local + S3）；未设置时回退 store.HasMasterTape。
func (e *ETACalculator) SetMasterTapeProbe(fn func(matchID, steam32ID int64) bool) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.masterTapeProb = fn
	e.mu.Unlock()
}

func (e *ETACalculator) hasMasterTape(matchID, steam32ID int64) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	probe := e.masterTapeProb
	e.mu.Unlock()
	if probe != nil {
		return probe(matchID, steam32ID)
	}
	if e.store != nil {
		return e.store.HasMasterTape(matchID, steam32ID)
	}
	return false
}

// SetTemplatesDir 绑定声明式模板目录，供 ETACalculator 基于 template.yaml 的 editing.mode 判定混剪模板。
func (e *ETACalculator) SetTemplatesDir(dir string) {
	if e == nil {
		return
	}
	cleaned := strings.TrimSpace(dir)
	e.mu.Lock()
	if e.templatesDir != cleaned {
		e.templatesDir = cleaned
		e.montageUpdatedAt = time.Time{}
		e.montageLoaded = false
		e.montageByID = nil
	}
	e.mu.Unlock()
}

// Invalidate 在任务终结后刷新历史耗时基线缓存。
func (e *ETACalculator) Invalidate() {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.baseline.updatedAt = time.Time{}
	e.montageUpdatedAt = time.Time{}
	e.mu.Unlock()
}

func (e *ETACalculator) isMontageTemplate(tplID string) bool {
	id := strings.TrimSpace(tplID)
	if id == "" {
		return false
	}
	if e == nil {
		return isMontageTemplateID(id)
	}
	now := time.Now()
	e.mu.Lock()
	dir := e.templatesDir
	fresh := !e.montageUpdatedAt.IsZero() && now.Sub(e.montageUpdatedAt) < etaBaselineTTL
	loaded := e.montageLoaded
	cachedMap := e.montageByID
	e.mu.Unlock()

	if dir == "" {
		return isMontageTemplateID(id)
	}
	if !fresh {
		list, _, ok := LoadTemplates(dir)
		m := make(map[string]bool, len(list))
		if ok {
			for _, t := range list {
				m[t.ID] = t.IsMontage
			}
		}
		e.mu.Lock()
		if e.templatesDir == dir {
			e.montageByID = m
			e.montageLoaded = ok
			e.montageUpdatedAt = now
		}
		e.mu.Unlock()
		loaded = ok
		cachedMap = m
	}
	if loaded {
		if isM, exists := cachedMap[id]; exists {
			return isM
		}
	}
	return isMontageTemplateID(id)
}

func isMontageTemplateID(tplID string) bool {
	id := strings.ToLower(strings.TrimSpace(tplID))
	switch id {
	case "cinema-combat-16x9", "combat-rush-9x16", "phonk-montage-9x16":
		return true
	default:
		return strings.Contains(id, "montage") || strings.Contains(id, "combat") || strings.Contains(id, "rush")
	}
}

func priorityTier(priority int) string {
	switch {
	case priority >= billing.PriorityCreatorSub:
		return "vip"
	case priority >= billing.PriorityCredits:
		return "standard"
	default:
		return "guest"
	}
}

func (e *ETACalculator) baselines(now time.Time) etaBaselines {
	if e == nil || e.store == nil {
		return etaBaselines{
			avgAnalyzeSec:      defaultAnalyzeSec,
			avgColdRenderSec:   defaultColdRenderSec,
			avgReuseStandard:   defaultReuseStandardSec,
			avgReuseMontageSec: defaultReuseMontageSec,
		}
	}
	e.mu.Lock()
	if !e.baseline.updatedAt.IsZero() && now.Sub(e.baseline.updatedAt) < etaBaselineTTL {
		b := e.baseline
		e.mu.Unlock()
		return b
	}
	e.mu.Unlock()

	b := etaBaselines{
		updatedAt:          now,
		avgAnalyzeSec:      defaultAnalyzeSec,
		avgColdRenderSec:   defaultColdRenderSec,
		avgReuseStandard:   defaultReuseStandardSec,
		avgReuseMontageSec: defaultReuseMontageSec,
	}

	samples, err := e.store.RecentTimingSamples(40)
	if err == nil && len(samples) > 0 {
		var analyzeDurs, coldDurs, reuseStdDurs, reuseMontageDurs []int
		for _, s := range samples {
			if s.ReadyAt > s.CreatedAt {
				d := int(s.ReadyAt - s.CreatedAt)
				if d >= 2 && d <= 300 {
					analyzeDurs = append(analyzeDurs, d)
				}
			}
			if s.RenderStartedAt > 0 && s.FinishedAt > s.RenderStartedAt {
				d := int(s.FinishedAt - s.RenderStartedAt)
				if d < 5 || d > 1800 {
					continue
				}
				if s.MasterReused {
					if e.isMontageTemplate(s.TemplateID) {
						reuseMontageDurs = append(reuseMontageDurs, d)
					} else {
						reuseStdDurs = append(reuseStdDurs, d)
					}
				} else {
					coldDurs = append(coldDurs, d)
				}
			}
		}
		if len(analyzeDurs) > 0 {
			b.avgAnalyzeSec = clampInt(intMedian(analyzeDurs), 10, 120)
		}
		if len(coldDurs) > 0 {
			b.avgColdRenderSec = clampInt(intMedian(coldDurs), 60, 600)
		}
		if len(reuseStdDurs) > 0 {
			b.avgReuseStandard = clampInt(intMedian(reuseStdDurs), 15, 180)
		}
		if len(reuseMontageDurs) > 0 {
			b.avgReuseMontageSec = clampInt(intMedian(reuseMontageDurs), 25, 240)
		}
	}

	e.mu.Lock()
	e.baseline = b
	e.mu.Unlock()
	return b
}

func (e *ETACalculator) reuseRenderSec(tplID string, b etaBaselines) int {
	if e.isMontageTemplate(tplID) {
		return b.avgReuseMontageSec
	}
	return b.avgReuseStandard
}

func (e *ETACalculator) estimateRenderSec(
	templateID string,
	isMasterReuse bool,
	clipTotalSec float64,
	b etaBaselines,
) int {
	composeSec := e.reuseRenderSec(templateID, b)
	if isMasterReuse {
		return composeSec
	}
	if clipTotalSec > 0 {
		// Dota 2 启动准备 + 逐段录制/seek + 模板合成；与历史冷录中位数温和融合。
		formula := 65 + int(math.Round(clipTotalSec*1.35)) + composeSec
		return clampInt((formula+b.avgColdRenderSec)/2, 70, 600)
	}
	return b.avgColdRenderSec
}

func (e *ETACalculator) remainingRenderSec(j ActiveQueueJob, isMasterReuse bool, b etaBaselines, nowUnix int64) int {
	total := e.estimateRenderSec(j.TemplateID, isMasterReuse, j.ClipTotalSec, b)
	composeSec := e.reuseRenderSec(j.TemplateID, b)

	switch j.Stage {
	case "uploading", "storing":
		return 15
	case "compositing":
		startRef := j.RenderStartedAt
		if startRef <= 0 {
			startRef = j.UpdatedAt
		}
		elapsed := int(maxInt64(0, nowUnix-startRef))
		rem := total - elapsed
		if rem > composeSec {
			rem = composeSec
		}
		return maxInt(15, rem)
	}

	startRef := j.RenderStartedAt
	if startRef <= 0 {
		startRef = j.UpdatedAt
	}
	elapsed := int(maxInt64(0, nowUnix-startRef))
	byElapsed := total - elapsed
	if j.Progress >= 20 && j.Progress < 95 && elapsed >= 10 {
		byProg := int(math.Round(float64(total) * float64(100-j.Progress) / 100.0))
		blended := (byElapsed + byProg) / 2
		return maxInt(20, blended)
	}
	return maxInt(20, byElapsed)
}

func (e *ETACalculator) remainingAnalyzeSec(j ActiveQueueJob, b etaBaselines, nowUnix int64) int {
	if j.Status != StatusAnalyzing {
		return 0
	}
	elapsed := int(maxInt64(0, nowUnix-j.CreatedAt))
	rem := b.avgAnalyzeSec - elapsed
	if j.Progress >= 20 && j.Progress < 98 {
		byProg := int(math.Round(float64(b.avgAnalyzeSec) * float64(100-j.Progress) / 100.0))
		if byProg > 0 {
			rem = (maxInt(5, rem) + byProg) / 2
		}
	}
	return clampInt(rem, 5, 120)
}

type dualPoolScheduler struct {
	gpu     intMinHeap
	compose intMinHeap
}

func newDualPoolScheduler(gpuSlots, composeSlots int, rendering []ActiveQueueJob, isReuseFn func(ActiveQueueJob) bool, remFn func(ActiveQueueJob, bool) int) *dualPoolScheduler {
	if gpuSlots <= 0 && composeSlots <= 0 {
		return nil
	}
	// 当仅配置 compose_only 节点而无 GPU 节点时，仍保留 0 槽 GPU 以避免误判。
	s := &dualPoolScheduler{}
	var gpuBusy, composeBusy []int
	for _, r := range rendering {
		reused := isReuseFn(r)
		rem := remFn(r, reused)
		if reused && composeSlots > 0 && len(composeBusy) < composeSlots {
			composeBusy = append(composeBusy, rem)
		} else {
			gpuBusy = append(gpuBusy, rem)
		}
	}
	if gpuSlots > 0 {
		s.gpu = make(intMinHeap, 0, maxInt(gpuSlots, len(gpuBusy)))
		s.gpu = append(s.gpu, gpuBusy...)
		for len(s.gpu) < gpuSlots {
			s.gpu = append(s.gpu, 0)
		}
		heap.Init(&s.gpu)
	}
	if composeSlots > 0 {
		s.compose = make(intMinHeap, 0, maxInt(composeSlots, len(composeBusy)))
		s.compose = append(s.compose, composeBusy...)
		for len(s.compose) < composeSlots {
			s.compose = append(s.compose, 0)
		}
		heap.Init(&s.compose)
	}
	return s
}

func (s *dualPoolScheduler) schedule(reused bool, readyAt, dur int) (etaStart, etaDone int) {
	if s == nil {
		return 0, 0
	}
	useCompose := false
	if reused && len(s.compose) > 0 {
		if len(s.gpu) == 0 || s.compose[0] <= s.gpu[0] {
			useCompose = true
		}
	}
	if useCompose {
		slotFree := heap.Pop(&s.compose).(int)
		etaStart = maxInt(slotFree, readyAt)
		etaDone = etaStart + dur
		heap.Push(&s.compose, etaDone)
		return etaStart, etaDone
	}
	if len(s.gpu) > 0 {
		slotFree := heap.Pop(&s.gpu).(int)
		etaStart = maxInt(slotFree, readyAt)
		etaDone = etaStart + dur
		heap.Push(&s.gpu, etaDone)
		return etaStart, etaDone
	}
	if len(s.compose) > 0 {
		slotFree := heap.Pop(&s.compose).(int)
		etaStart = maxInt(slotFree, readyAt)
		etaDone = etaStart + dur
		heap.Push(&s.compose, etaDone)
		return etaStart, etaDone
	}
	return 0, 0
}

func resolveWorkerPoolCounts(workers *WorkerRegistry, now time.Time, offlineAfter time.Duration, snap WorkerStatusSnapshot, workerOfflineConfirmed bool) (gpuSlots, composeSlots int) {
	if workerOfflineConfirmed {
		return 0, 0
	}
	if workers != nil && snap.ActiveWorkers > 0 {
		for _, w := range workers.ListWorkers(now, offlineAfter) {
			if !w.Online {
				continue
			}
			if NormalizeWorkerCapability(w.Capability) == WorkerCapComposeOnly {
				composeSlots++
			} else {
				gpuSlots++
			}
		}
		if gpuSlots+composeSlots > 0 {
			return gpuSlots, composeSlots
		}
	}
	if snap.ActiveWorkers > 0 {
		return snap.ActiveWorkers, 0
	}
	return 1, 0
}

// PopulateJobs 为列表中的活跃任务批量计算并填充 QueueInfo（终态任务保持 nil）。
func (e *ETACalculator) PopulateJobs(list []*Job, workers *WorkerRegistry, offlineAfter time.Duration, readyRequireWorker bool) {
	if e == nil || e.store == nil || len(list) == 0 {
		return
	}
	hasActive := false
	for _, j := range list {
		if j != nil && (j.Status == StatusAnalyzing || j.Status == StatusReadyToRender || j.Status == StatusRendering) {
			hasActive = true
			break
		}
	}
	if !hasActive {
		return
	}

	now := time.Now()
	nowUnix := now.Unix()
	active, err := e.store.ListActiveQueueSnapshots()
	if err != nil {
		return
	}
	b := e.baselines(now)
	snap := WorkerStatusSnapshot{LastSeenSec: -1}
	if workers != nil {
		snap = workers.Snapshot(now, offlineAfter)
	}

	workerOnline := snap.Online
	workerOfflineConfirmed := snap.OfflineAlert || (readyRequireWorker && !snap.Online)
	gpuSlots, composeSlots := resolveWorkerPoolCounts(workers, now, offlineAfter, snap, workerOfflineConfirmed)
	simWorkers := gpuSlots + composeSlots

	var (
		rendering []ActiveQueueJob
		queued    []ActiveQueueJob
		analyzing []ActiveQueueJob
	)
	for _, a := range active {
		switch a.Status {
		case StatusRendering:
			rendering = append(rendering, a)
		case StatusReadyToRender:
			queued = append(queued, a)
		case StatusAnalyzing:
			analyzing = append(analyzing, a)
		}
	}

	// 分析队列 FIFO 顺序（created_at ASC, rowid ASC）
	sort.Slice(analyzing, func(i, j int) bool {
		if analyzing[i].CreatedAt != analyzing[j].CreatedAt {
			return analyzing[i].CreatedAt < analyzing[j].CreatedAt
		}
		return analyzing[i].RowID < analyzing[j].RowID
	})
	analyzePos := make(map[string]int, len(analyzing))
	for i, a := range analyzing {
		analyzePos[a.ID] = i
	}

	// 渲染排队顺序严格与 ClaimNext 一致：priority DESC, created_at ASC, rowid ASC
	waiting := make([]ActiveQueueJob, 0, len(queued)+len(analyzing))
	waiting = append(waiting, queued...)
	waiting = append(waiting, analyzing...)
	sort.Slice(waiting, func(i, j int) bool {
		if waiting[i].Priority != waiting[j].Priority {
			return waiting[i].Priority > waiting[j].Priority
		}
		if waiting[i].CreatedAt != waiting[j].CreatedAt {
			return waiting[i].CreatedAt < waiting[j].CreatedAt
		}
		return waiting[i].RowID < waiting[j].RowID
	})

	// 预检测各 (match, steam32) 本地母带状态（按对局去重，避免重复 stat 磁盘）
	type matchKey struct {
		matchID   int64
		steam32ID int64
	}
	diskMaster := make(map[matchKey]bool)
	hasDiskMaster := func(m, s32 int64) bool {
		k := matchKey{m, s32}
		if v, ok := diskMaster[k]; ok {
			return v
		}
		v := e.hasMasterTape(m, s32)
		diskMaster[k] = v
		return v
	}

	// 已被前序任务覆盖（正在渲染或排在前面）的对局，后续同局任务会命中母带
	willHaveMaster := make(map[matchKey]bool)
	infoByID := make(map[string]*QueueInfo, len(active))

	// 1. 初始化双池最小堆（GPU 池 + 纯合成 Compose 池）
	var sched *dualPoolScheduler
	if simWorkers > 0 {
		sched = newDualPoolScheduler(
			gpuSlots, composeSlots, rendering,
			func(r ActiveQueueJob) bool { return r.MasterReused || hasDiskMaster(r.MatchID, r.Steam32ID) },
			func(r ActiveQueueJob, reused bool) int { return e.remainingRenderSec(r, reused, b, nowUnix) },
		)
		for _, r := range rendering {
			reused := r.MasterReused || hasDiskMaster(r.MatchID, r.Steam32ID)
			rem := e.remainingRenderSec(r, reused, b, nowUnix)
			willHaveMaster[matchKey{r.MatchID, r.Steam32ID}] = true
			infoByID[r.ID] = &QueueInfo{
				AheadRendering: 0,
				AheadQueued:    0,
				AheadAnalyzing: 0,
				AheadTotal:     0,
				QueueTotal:     len(waiting),
				ActiveWorkers:  snap.ActiveWorkers,
				WorkerOnline:   !workerOfflineConfirmed && (workerOnline || !snap.EverSeen),
				ETAStartSec:    0,
				ETADoneSec:     rem,
				IsMasterReuse:  reused,
				PriorityTier:   priorityTier(r.Priority),
				MayBePreempted: false,
			}
		}
	} else {
		for _, r := range rendering {
			reused := r.MasterReused || hasDiskMaster(r.MatchID, r.Steam32ID)
			willHaveMaster[matchKey{r.MatchID, r.Steam32ID}] = true
			infoByID[r.ID] = &QueueInfo{
				QueueTotal:     len(waiting),
				ActiveWorkers:  0,
				WorkerOnline:   false,
				IsMasterReuse:  reused,
				PriorityTier:   priorityTier(r.Priority),
				MayBePreempted: false,
			}
		}
	}

	// 2. 顺序模拟 waiting 队列（按真实出队优先级）
	aheadQueued := 0
	aheadAnalyzing := 0
	for _, wj := range waiting {
		mk := matchKey{wj.MatchID, wj.Steam32ID}
		reused := hasDiskMaster(wj.MatchID, wj.Steam32ID) || willHaveMaster[mk]
		willHaveMaster[mk] = true

		estDur := e.estimateRenderSec(wj.TemplateID, reused, wj.ClipTotalSec, b)
		remAnalyze := 0
		aPos := 0
		if wj.Status == StatusAnalyzing {
			aPos = analyzePos[wj.ID]
			remAnalyze = e.remainingAnalyzeSec(wj, b, nowUnix) + aPos*b.avgAnalyzeSec
		}

		etaStart := 0
		etaDone := 0
		if sched != nil {
			etaStart, etaDone = sched.schedule(reused, remAnalyze, estDur)
		}

		infoByID[wj.ID] = &QueueInfo{
			AheadRendering:       len(rendering),
			AheadQueued:          aheadQueued,
			AheadAnalyzing:       aheadAnalyzing,
			AheadTotal:           len(rendering) + aheadQueued + aheadAnalyzing,
			QueueTotal:           len(waiting),
			AnalyzeQueuePosition: aPos,
			ActiveWorkers:        snap.ActiveWorkers,
			WorkerOnline:         !workerOfflineConfirmed && (workerOnline || !snap.EverSeen),
			ETAStartSec:          etaStart,
			ETADoneSec:           etaDone,
			IsMasterReuse:        reused,
			PriorityTier:         priorityTier(wj.Priority),
			MayBePreempted:       wj.Priority < billing.PriorityCreatorSub,
		}

		if wj.Status == StatusReadyToRender {
			aheadQueued++
		} else {
			aheadAnalyzing++
		}
	}

	for _, j := range list {
		if j == nil {
			continue
		}
		if qi, ok := infoByID[j.ID]; ok {
			j.QueueInfo = qi
		}
	}
}

// EstimateBeforeSubmit 模拟「若此刻按 priority 提交 1 个（或 batch 多个）新任务」的实时排队与预计耗时。
func (e *ETACalculator) EstimateBeforeSubmit(
	priority int,
	matchID, steam32ID int64,
	templateIDs []string,
	hasMasterTape bool,
	workers *WorkerRegistry,
	offlineAfter time.Duration,
	readyRequireWorker bool,
) *billing.QueueEstimate {
	if e == nil || e.store == nil {
		return nil
	}
	if len(templateIDs) == 0 {
		templateIDs = []string{DefaultTemplateID}
	}

	now := time.Now()
	nowUnix := now.Unix()
	active, err := e.store.ListActiveQueueSnapshots()
	if err != nil {
		return nil
	}
	b := e.baselines(now)
	snap := WorkerStatusSnapshot{LastSeenSec: -1}
	if workers != nil {
		snap = workers.Snapshot(now, offlineAfter)
	}
	workerOfflineConfirmed := snap.OfflineAlert || (readyRequireWorker && !snap.Online)
	simWorkers := snap.ActiveWorkers
	if simWorkers <= 0 {
		if workerOfflineConfirmed {
			simWorkers = 0
		} else {
			simWorkers = 1
		}
	}

	var (
		rendering []ActiveQueueJob
		waiting   []ActiveQueueJob
		analyzing int
		queued    int
	)
	for _, a := range active {
		switch a.Status {
		case StatusRendering:
			rendering = append(rendering, a)
		case StatusReadyToRender:
			waiting = append(waiting, a)
			queued++
		case StatusAnalyzing:
			waiting = append(waiting, a)
			analyzing++
		}
	}
	sort.Slice(waiting, func(i, j int) bool {
		if waiting[i].Priority != waiting[j].Priority {
			return waiting[i].Priority > waiting[j].Priority
		}
		if waiting[i].CreatedAt != waiting[j].CreatedAt {
			return waiting[i].CreatedAt < waiting[j].CreatedAt
		}
		return waiting[i].RowID < waiting[j].RowID
	})

	simulateForPriority := func(prio int) (aheadTotal int, etaStart int, etaDone int) {
		gpuSlots, composeSlots := resolveWorkerPoolCounts(workers, now, offlineAfter, snap, workerOfflineConfirmed)
		if gpuSlots+composeSlots <= 0 {
			ahead := len(rendering)
			for _, wj := range waiting {
				if wj.Priority >= prio {
					ahead++
				}
			}
			return ahead, 0, 0
		}
		type matchKey struct {
			m, s int64
		}
		willHaveMaster := make(map[matchKey]bool)
		for _, r := range rendering {
			willHaveMaster[matchKey{r.MatchID, r.Steam32ID}] = true
		}
		sched := newDualPoolScheduler(
			gpuSlots, composeSlots, rendering,
			func(r ActiveQueueJob) bool { return r.MasterReused || e.hasMasterTape(r.MatchID, r.Steam32ID) },
			func(r ActiveQueueJob, reused bool) int { return e.remainingRenderSec(r, reused, b, nowUnix) },
		)

		ahead := len(rendering)
		for _, wj := range waiting {
			if wj.Priority < prio {
				break
			}
			ahead++
			mk := matchKey{wj.MatchID, wj.Steam32ID}
			reused := e.hasMasterTape(wj.MatchID, wj.Steam32ID) || willHaveMaster[mk]
			willHaveMaster[mk] = true
			estDur := e.estimateRenderSec(wj.TemplateID, reused, wj.ClipTotalSec, b)
			sched.schedule(reused, 0, estDur)
		}

		// 新任务本身的准备（分析）耗时：若已命中本地预览缓存则几乎为 0，否则用 avgAnalyzeSec
		selfAnalyze := b.avgAnalyzeSec
		if matchID > 0 && steam32ID > 0 && e.store.HasValidPreview(matchID, steam32ID) {
			selfAnalyze = 3
		}
		masterReady := hasMasterTape
		if matchID > 0 && steam32ID > 0 && willHaveMaster[matchKey{matchID, steam32ID}] {
			masterReady = true
		}

		firstStart := -1
		lastDone := 0
		for idx, tplID := range templateIDs {
			estDur := e.estimateRenderSec(tplID, masterReady, 0, b)
			start, done := sched.schedule(masterReady, selfAnalyze, estDur)
			if idx == 0 {
				firstStart = start
			}
			if done > lastDone {
				lastDone = done
			}
			// 同一批次后续模板必然复用第一套产出的母带
			masterReady = true
		}
		if firstStart < 0 {
			firstStart = 0
		}
		return ahead, firstStart, lastDone
	}

	ahead, etaStart, etaDone := simulateForPriority(priority)

	vipDone := 0
	if priority < billing.PriorityCreatorSub && simWorkers > 0 {
		_, _, candVIP := simulateForPriority(billing.PriorityCreatorSub)
		if candVIP > 0 && candVIP+30 <= etaDone {
			vipDone = candVIP
		}
	}

	loadLevel := "idle"
	switch {
	case workerOfflineConfirmed:
		loadLevel = "offline"
	case len(rendering)+len(waiting) == 0:
		loadLevel = "idle"
	case len(waiting) >= 3 || etaStart >= 300:
		loadLevel = "busy"
	default:
		loadLevel = "normal"
	}

	return &billing.QueueEstimate{
		LoadLevel:         loadLevel,
		QueueDepth:        queued + analyzing,
		RenderingCount:    len(rendering),
		AnalyzingCount:    analyzing,
		ActiveWorkers:     snap.ActiveWorkers,
		WorkerOnline:      !workerOfflineConfirmed && (snap.Online || !snap.EverSeen),
		AheadTotal:        ahead,
		ETAStartSec:       etaStart,
		ETADoneSec:        etaDone,
		VIPEtaDoneSec:     vipDone,
		IsMasterReuse:     hasMasterTape,
		AvgColdRenderSec:  b.avgColdRenderSec,
		AvgReuseRenderSec: e.reuseRenderSec(templateIDs[0], b),
	}
}

// RecentTimingSamples 返回最近 limit 条已完成任务的耗时字段，用于计算动态 ETA 基线。
func (s *Store) RecentTimingSamples(limit int) ([]JobTimingSample, error) {
	if limit <= 0 {
		limit = 40
	}
	rows, err := s.db.Query(
		`SELECT template_id, master_reused, created_at, ready_at, render_started_at, finished_at
		 FROM jobs
		 WHERE status = ? AND finished_at > 0
		 ORDER BY finished_at DESC LIMIT ?`,
		StatusDone, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]JobTimingSample, 0, limit)
	for rows.Next() {
		var (
			item      JobTimingSample
			reusedInt int
		)
		if err := rows.Scan(
			&item.TemplateID, &reusedInt,
			&item.CreatedAt, &item.ReadyAt, &item.RenderStartedAt, &item.FinishedAt,
		); err != nil {
			return nil, err
		}
		item.MasterReused = reusedInt != 0
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListActiveQueueSnapshots 返回全部在途任务（analyzing/ready_to_render/rendering）的轻量队列快照。
func (s *Store) ListActiveQueueSnapshots() ([]ActiveQueueJob, error) {
	rows, err := s.db.Query(
		`SELECT rowid, id, match_id, steam32_id, template_id, priority, status, stage, progress,
		        master_reused, highlights, created_at, ready_at, render_started_at, updated_at
		 FROM jobs
		 WHERE status IN (?, ?, ?)
		 ORDER BY priority DESC, created_at ASC, rowid ASC`,
		StatusAnalyzing, StatusReadyToRender, StatusRendering,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ActiveQueueJob, 0)
	for rows.Next() {
		var (
			item       ActiveQueueJob
			reusedInt  int
			highlights string
		)
		if err := rows.Scan(
			&item.RowID, &item.ID, &item.MatchID, &item.Steam32ID, &item.TemplateID,
			&item.Priority, &item.Status, &item.Stage, &item.Progress,
			&reusedInt, &highlights, &item.CreatedAt, &item.ReadyAt, &item.RenderStartedAt, &item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		item.MasterReused = reusedInt != 0
		if highlights != "" {
			var h analyzer.Highlights
			if json.Unmarshal([]byte(highlights), &h) == nil {
				item.ClipCount = len(h.Clips)
				for _, c := range h.Clips {
					if c.EndSec > c.StartSec {
						item.ClipTotalSec += c.EndSec - c.StartSec
					}
				}
			}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// intMinHeap 实现 container/heap 接口，用于多 Worker 空闲时刻模拟。
type intMinHeap []int

func (h intMinHeap) Len() int           { return len(h) }
func (h intMinHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h intMinHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *intMinHeap) Push(x any)        { *h = append(*h, x.(int)) }
func (h *intMinHeap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

func intMedian(vals []int) int {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]int, len(vals))
	copy(cp, vals)
	sort.Ints(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
