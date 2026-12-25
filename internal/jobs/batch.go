package jobs

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/j9kkk/dotamoment/internal/analyzer"
	"github.com/j9kkk/dotamoment/internal/auth"
	"github.com/j9kkk/dotamoment/internal/billing"
	"github.com/j9kkk/dotamoment/internal/notify"
	"github.com/j9kkk/dotamoment/internal/replay"
)

const (
	maxBatchBodyBytes = 64 << 10 // 64 KiB
	minBatchTemplates = 2
	maxBatchTemplates = 4
)

type batchCreateJobReq struct {
	MatchID     int64           `json:"match_id"`
	Steam32ID   int64           `json:"steam32_id"`
	TemplateIDs []string        `json:"template_ids"`
	Force       bool            `json:"force"`
	Quality     string          `json:"quality"`
	BGM         string          `json:"bgm"`
	Watermark   *bool           `json:"watermark"`
	ShowCallout *bool           `json:"show_callout"`
	CustomTag   string          `json:"custom_tag"`
	CustomClips []CustomClipReq `json:"custom_clips"`
	ClipSource  string          `json:"clip_source"`
}

// BatchEstimateItem 是 POST /api/jobs/batch/estimate 中单个模板的权益裁决项。
type BatchEstimateItem struct {
	TemplateID string                 `json:"template_id"`
	Decision   billing.PolicyDecision `json:"decision"`
}

// BatchEstimateResponse 是 POST /api/jobs/batch/estimate 的冻结响应结构。
type BatchEstimateResponse struct {
	Allowed           bool                   `json:"allowed"`
	DenialCode        string                 `json:"denial_code"`
	DenialMessage     string                 `json:"denial_message"`
	TotalCostCredits  int                    `json:"total_cost_credits"`
	AvailableCredits  int                    `json:"available_credits"`
	SubQuotaUsed      int                    `json:"sub_quota_used"`
	SubQuotaRemaining int                    `json:"sub_quota_remaining"`
	Items             []BatchEstimateItem    `json:"items"`
	QueueEstimate     *billing.QueueEstimate `json:"queue_estimate,omitempty"`
}

type simulatedBatchItem struct {
	templateID    string
	decision      billing.PolicyDecision
	effectiveOpts *RenderOptions
	reused        bool
	existingJob   *Job
}

type batchSimulation struct {
	items                []simulatedBatchItem
	activeSub            *billing.Subscription
	allowed              bool
	denialStatus         int
	denialCode           string
	denialMessage        string
	denialDecision       *billing.PolicyDecision
	totalCostCredits     int
	totalRequiredCredits int
	availableCredits     int
	subQuotaUsed         int
	subQuotaRemaining    int
	newCount             int
}

func (s *Server) validateBatchTemplates(raw []string) ([]string, error) {
	if len(raw) < minBatchTemplates || len(raw) > maxBatchTemplates {
		return nil, fmt.Errorf("template_ids 数量必须在 %d 到 %d 个之间", minBatchTemplates, maxBatchTemplates)
	}
	templates, _, loaded := s.templates()
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		tid := strings.TrimSpace(r)
		if tid == "" {
			return nil, errors.New("template_ids 包含空模板 ID")
		}
		if _, dup := seen[tid]; dup {
			return nil, fmt.Errorf("template_ids 存在重复模板: %s", tid)
		}
		if exists, regLoaded := s.hasRenderableTemplate(tid); regLoaded && !exists {
			return nil, fmt.Errorf("不存在的模板: %s", tid)
		} else if !regLoaded && loaded && !hasTemplate(templates, tid) {
			return nil, fmt.Errorf("不存在的模板: %s", tid)
		}
		if !loaded && !templateIDRe.MatchString(tid) {
			return nil, fmt.Errorf("非法的模板 ID: %s", tid)
		}
		seen[tid] = struct{}{}
		out = append(out, tid)
	}
	return out, nil
}

func (s *Server) simulateBatchDecisions(
	id auth.Identity,
	matchID, steam32ID int64,
	templateIDs []string,
	opts *RenderOptions,
	effectiveClipSource string,
	clientIP string,
	checkReuse bool,
	ownerKey string,
) (*batchSimulation, error) {
	engine := s.PolicyEngine
	if engine == nil {
		engine = billing.NewPolicyEngine(billing.DefaultPricingConfig())
		s.WirePolicyTemplates(engine)
	}

	now := time.Now()
	masterAvailable := matchID > 0 && steam32ID > 0 && s.HasMasterTape(matchID, steam32ID)

	var (
		initialBalance int
		remBalance     int
		activeSub      *billing.Subscription
		simSub         *billing.Subscription
		simGuestQuota  auth.GuestQuotaStatus
	)

	if s.AuthEnabled {
		if id.Authenticated && id.User != nil && s.BillingStore != nil {
			acc, err := s.BillingStore.GetAccount(id.User.ID)
			if err != nil {
				return nil, err
			}
			initialBalance = acc.Balance
			remBalance = acc.Balance

			sub, err := s.BillingStore.GetActiveSubscription(id.User.ID)
			if err != nil {
				return nil, err
			}
			if sub != nil && sub.IsActive(now) {
				activeSub = sub
				eff := sub.EffectiveAt(now)
				cp := *eff
				simSub = &cp
			}
		} else if !id.Authenticated && s.AuthStore != nil {
			q, err := s.AuthStore.GetGuestQuota(id.GuestID, clientIP, now)
			if err != nil {
				return nil, err
			}
			simGuestQuota = q
		}
	}

	sim := &batchSimulation{
		items:            make([]simulatedBatchItem, 0, len(templateIDs)),
		activeSub:        activeSub,
		allowed:          true,
		availableCredits: initialBalance,
	}

	for _, tplID := range templateIDs {
		dec := engine.EvaluatePolicy(billing.PolicyInput{
			AuthEnabled:   s.AuthEnabled,
			Identity:      id,
			Subscription:  simSub,
			Balance:       remBalance,
			GuestQuota:    simGuestQuota,
			TemplateID:    tplID,
			Quality:       opts.Quality,
			BGM:           opts.BGM,
			Watermark:     opts.Watermark,
			CustomTag:     opts.CustomTag,
			CustomClips:   len(opts.CustomClips),
			ClipSource:    effectiveClipSource,
			HasMasterTape: masterAvailable,
		})

		// 先判越权（403）：不进入去重，整批拒绝。
		if !dec.Allowed && dec.HTTPStatus == http.StatusForbidden {
			if sim.allowed {
				decCopy := dec
				sim.allowed = false
				sim.denialStatus = http.StatusForbidden
				sim.denialCode = dec.DenialCode
				sim.denialMessage = dec.DenialMessage
				sim.denialDecision = &decCopy
			}
			sim.items = append(sim.items, simulatedBatchItem{
				templateID: tplID,
				decision:   dec,
			})
			if checkReuse {
				// POST /api/jobs/batch 遇到 403 立即短路返回。
				return sim, nil
			}
			continue
		}

		// 构造规范化 effectiveOpts：
		// AUTH_ENABLED=1 时采用服务端权威覆写；
		// AUTH_ENABLED=0 时原样保留 opts.Normalize()（包括 Watermark == nil）。
		effectiveOpts := opts.Normalize()
		if len(effectiveOpts.CustomClips) > 0 {
			effectiveOpts.ClipSource = effectiveClipSource
		}
		if s.AuthEnabled {
			effectiveOpts.Quality = dec.EffectiveQuality
			wm := dec.EffectiveWatermark
			effectiveOpts.Watermark = &wm
		}

		// 查重（仅 POST /api/jobs/batch 且 !force）
		if checkReuse {
			var (
				existing *Job
				err      error
			)
			if s.AuthEnabled {
				existing, err = s.Store.FindReusableWithOptionsByUser(ownerKey, matchID, steam32ID, tplID, effectiveOpts)
			} else {
				existing, err = s.Store.FindReusableWithOptions(matchID, steam32ID, tplID, effectiveOpts)
			}
			if err != nil {
				return nil, err
			}
			if existing != nil {
				reusedDec := dec
				reusedDec.CostCredits = 0
				sim.items = append(sim.items, simulatedBatchItem{
					templateID:    tplID,
					decision:      reusedDec,
					effectiveOpts: effectiveOpts,
					reused:        true,
					existingJob:   existing,
				})
				masterAvailable = true
				continue
			}
		}

		sim.newCount++
		sim.totalRequiredCredits += dec.CostCredits

		if !dec.Allowed {
			if sim.allowed {
				decCopy := dec
				sim.allowed = false
				status := dec.HTTPStatus
				if status == 0 {
					status = http.StatusPaymentRequired
				}
				sim.denialStatus = status
				sim.denialCode = dec.DenialCode
				sim.denialMessage = dec.DenialMessage
				sim.denialDecision = &decCopy
			}
			sim.items = append(sim.items, simulatedBatchItem{
				templateID:    tplID,
				decision:      dec,
				effectiveOpts: effectiveOpts,
			})
			masterAvailable = true
			continue
		}

		sim.totalCostCredits += dec.CostCredits
		switch dec.BillingMode {
		case billing.BillingModeCredits:
			remBalance -= dec.CostCredits
			if remBalance < 0 {
				remBalance = 0
			}
		case billing.BillingModeSubQuota:
			sim.subQuotaUsed++
			if simSub != nil {
				simSub.UsedQuota++
				if simSub.QuotaRemaining > 0 {
					simSub.QuotaRemaining--
				}
			}
		case billing.BillingModeGuestQuota:
			if simGuestQuota.Remaining > 0 {
				simGuestQuota.Remaining--
			}
			simGuestQuota.Used++
		}
		masterAvailable = true

		sim.items = append(sim.items, simulatedBatchItem{
			templateID:    tplID,
			decision:      dec,
			effectiveOpts: effectiveOpts,
		})
	}

	if simSub != nil {
		sim.subQuotaRemaining = simSub.QuotaRemaining
	}
	return sim, nil
}

func (s *Server) handleEstimateBatch(w http.ResponseWriter, r *http.Request) {
	var req batchCreateJobReq
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBatchBodyBytes)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	tplIDs, err := s.validateBatchTemplates(req.TemplateIDs)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rawOpts := &RenderOptions{
		Quality:     req.Quality,
		BGM:         req.BGM,
		Watermark:   req.Watermark,
		ShowCallout: req.ShowCallout,
		CustomTag:   req.CustomTag,
		CustomClips: req.CustomClips,
		ClipSource:  req.ClipSource,
	}
	if err := rawOpts.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	opts := rawOpts.Normalize()
	effectiveClipSource := s.resolveEffectiveClipSource(req.MatchID, req.Steam32ID, opts)

	id := auth.IdentityFromContext(r.Context())
	clientIP := ClientIP(r, s.TrustProxyHeaders)
	sim, err := s.simulateBatchDecisions(id, req.MatchID, req.Steam32ID, tplIDs, opts, effectiveClipSource, clientIP, false, id.OwnerKey())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "预估批量任务费用失败: "+err.Error())
		return
	}

	respItems := make([]BatchEstimateItem, 0, len(sim.items))
	for _, it := range sim.items {
		respItems = append(respItems, BatchEstimateItem{
			TemplateID: it.templateID,
			Decision:   it.decision,
		})
	}
	totalCost := sim.totalRequiredCredits
	if sim.allowed {
		totalCost = sim.totalCostCredits
	}
	var queueEst *billing.QueueEstimate
	if calc := s.etaCalc(); calc != nil && len(sim.items) > 0 {
		prio := sim.items[0].decision.Priority
		hasMaster := req.MatchID > 0 && req.Steam32ID > 0 && s.HasMasterTape(req.MatchID, req.Steam32ID)
		queueEst = calc.EstimateBeforeSubmit(prio, req.MatchID, req.Steam32ID, tplIDs, hasMaster, s.Workers, s.workerOfflineWindow(), s.ReadyRequireWorker)
	}
	writeJSON(w, http.StatusOK, BatchEstimateResponse{
		Allowed:           sim.allowed,
		DenialCode:        sim.denialCode,
		DenialMessage:     sim.denialMessage,
		TotalCostCredits:  totalCost,
		AvailableCredits:  sim.availableCredits,
		SubQuotaUsed:      sim.subQuotaUsed,
		SubQuotaRemaining: sim.subQuotaRemaining,
		Items:             respItems,
		QueueEstimate:     queueEst,
	})
}

func (s *Server) handleCreateBatch(w http.ResponseWriter, r *http.Request) {
	if auth.AuthErrorFromContext(r.Context()) == auth.AuthErrorUserBanned {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"code":  auth.AuthErrorUserBanned,
			"error": "账号已被封禁，无法继续操作",
		})
		return
	}
	var req batchCreateJobReq
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBatchBodyBytes)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if req.MatchID <= 0 || req.Steam32ID <= 0 {
		writeErr(w, http.StatusBadRequest, "match_id 与 steam32_id 都必须为正整数")
		return
	}
	tplIDs, err := s.validateBatchTemplates(req.TemplateIDs)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rawOpts := &RenderOptions{
		Quality:     req.Quality,
		BGM:         req.BGM,
		Watermark:   req.Watermark,
		ShowCallout: req.ShowCallout,
		CustomTag:   req.CustomTag,
		CustomClips: req.CustomClips,
		ClipSource:  req.ClipSource,
	}
	if err := rawOpts.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	opts := rawOpts.Normalize()

	// Step 1: 内容安全审核严格位于获取 createMu 与任何 SQLite 写事务之前（不持锁发外网 HTTP）。
	if s.Moderator != nil && strings.TrimSpace(opts.CustomTag) != "" {
		var callerMPOpenID string
		if id := auth.IdentityFromContext(r.Context()); id.Authenticated && id.User != nil {
			callerMPOpenID = strings.TrimSpace(id.User.WeChatMPOpenID)
		}
		modRes := s.Moderator.CheckText(r.Context(), opts.CustomTag, callerMPOpenID)
		if !modRes.Allowed {
			msg := strings.TrimSpace(modRes.Message)
			if msg == "" {
				msg = "自定义角标包含违规内容，请修改后重试"
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": msg,
				"code":  notify.CodeContentUnsafe,
			})
			return
		}
	}

	id := auth.IdentityFromContext(r.Context())
	ownerKey := id.OwnerKey()
	clientIP := ClientIP(r, s.TrustProxyHeaders)

	// Step 2: 全程在 createMu 临界区内串行执行防伪造校验、刷新余额/配额、去重、模拟批价、IP 上限校验与单事务建单。
	s.createMu.Lock()

	effectiveClipSource := s.resolveEffectiveClipSource(req.MatchID, req.Steam32ID, opts)
	sim, err := s.simulateBatchDecisions(id, req.MatchID, req.Steam32ID, tplIDs, opts, effectiveClipSource, clientIP, !req.Force, ownerKey)
	if err != nil {
		s.createMu.Unlock()
		writeErr(w, http.StatusInternalServerError, "评估批量任务权益失败: "+err.Error())
		return
	}
	if !sim.allowed {
		s.createMu.Unlock()
		status := sim.denialStatus
		if status == 0 {
			status = http.StatusPaymentRequired
		}
		errMsg := sim.denialMessage
		if status == http.StatusPaymentRequired && sim.denialCode == billing.DenialInsufficientCredits {
			errMsg = fmt.Sprintf("积分不足：本次批量任务共需要 %d 积分，当前可用 %d 积分", sim.totalRequiredCredits, sim.availableCredits)
		}
		writeJSON(w, status, billing.APIError{
			Error:            errMsg,
			Code:             sim.denialCode,
			RequiredCredits:  sim.totalRequiredCredits,
			AvailableCredits: sim.availableCredits,
			Decision:         sim.denialDecision,
		})
		return
	}

	// 全部复用分支：跳过 MaxInFlightPerIP、跳过写事务、跳过 analyzeBatch。
	if sim.newCount == 0 {
		s.createMu.Unlock()
		respJobs := make([]map[string]any, 0, len(sim.items))
		for _, it := range sim.items {
			respJobs = append(respJobs, buildBatchJobRespItem(it.existingJob, true, s.AuthEnabled))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"batch_id":           "",
			"total_cost_credits": 0,
			"jobs":               respJobs,
		})
		return
	}

	// 单 IP 在途上限校验（管理员豁免）：inFlight + newCount > MaxInFlightPerIP 整批 429，0 建单。
	if !id.IsAdmin() && s.MaxInFlightPerIP > 0 && clientIP != "" {
		inFlight, err := s.Store.CountInFlightByIP(clientIP)
		if err != nil {
			s.createMu.Unlock()
			writeErr(w, http.StatusInternalServerError, "查询在途任务数失败: "+err.Error())
			return
		}
		if inFlight+sim.newCount > s.MaxInFlightPerIP {
			s.createMu.Unlock()
			writeErr(w, http.StatusTooManyRequests, "当前排队任务数已达上限，请等待已有任务完成后再提交")
			return
		}
	}

	batchHex, err := newJobID()
	if err != nil {
		s.createMu.Unlock()
		writeErr(w, http.StatusInternalServerError, "生成批次 ID 失败")
		return
	}
	batchID := "b_" + batchHex

	txItems := make([]BatchCreateItem, 0, sim.newCount)
	newItemIndices := make([]int, 0, sim.newCount)
	now := time.Now()
	for idx, it := range sim.items {
		if it.reused {
			continue
		}
		jobID, jerr := newJobID()
		if jerr != nil {
			s.createMu.Unlock()
			writeErr(w, http.StatusInternalServerError, "生成任务 ID 失败")
			return
		}
		var shareToken string
		if s.AuthEnabled {
			shareToken, jerr = newShareToken()
			if jerr != nil {
				s.createMu.Unlock()
				writeErr(w, http.StatusInternalServerError, "生成分享令牌失败")
				return
			}
		}

		dec := it.decision
		billingState := BillingStateNone
		userID := ""
		priority := 0
		costCredits := 0
		var beforeInsert func(tx *sql.Tx) error

		if s.AuthEnabled {
			userID = ownerKey
			priority = dec.Priority
			costCredits = dec.CostCredits
			switch dec.BillingMode {
			case billing.BillingModeCredits:
				if dec.CostCredits > 0 {
					billingState = BillingStateFrozen
				}
			case billing.BillingModeSubQuota:
				billingState = BillingStateSubQuota
			case billing.BillingModeGuestQuota:
				billingState = BillingStateGuestQuota
			}

			decCopy := dec
			jidCopy := jobID
			subCopy := sim.activeSub
			beforeInsert = func(tx *sql.Tx) error {
				switch decCopy.BillingMode {
				case billing.BillingModeCredits:
					if decCopy.CostCredits > 0 && s.BillingStore != nil && id.User != nil {
						return s.BillingStore.FreezeTx(tx, id.User.ID, decCopy.CostCredits, jidCopy)
					}
				case billing.BillingModeSubQuota:
					if s.BillingStore != nil && subCopy != nil {
						return s.BillingStore.ConsumeSubQuotaTx(tx, subCopy.ID)
					}
				case billing.BillingModeGuestQuota:
					if s.AuthStore != nil {
						return s.AuthStore.ConsumeGuestQuotaTx(tx, id.GuestID, clientIP, now)
					}
				}
				return nil
			}
		}

		txItems = append(txItems, BatchCreateItem{
			Params: CreateParams{
				ID:           jobID,
				BatchID:      batchID,
				MatchID:      req.MatchID,
				Steam32ID:    req.Steam32ID,
				TemplateID:   it.templateID,
				TemplateHash: s.templateHashFor(it.templateID),
				Priority:     priority,
				Options:      it.effectiveOpts,
				ClientIP:     clientIP,
				UserID:       userID,
				CostCredits:  costCredits,
				BillingState: billingState,
				ReuseQuoted:  dec.HasMasterTape,
				ShareToken:   shareToken,
			},
			BeforeInsert: beforeInsert,
		})
		newItemIndices = append(newItemIndices, idx)
	}

	createdJobs, err := s.Store.CreateBatchWithBillingTx(txItems)
	s.createMu.Unlock()
	if err != nil {
		switch {
		case errors.Is(err, billing.ErrInsufficientCredits):
			writeJSON(w, http.StatusPaymentRequired, billing.APIError{
				Error:            "积分不足，请先充值后再提交任务",
				Code:             billing.DenialInsufficientCredits,
				RequiredCredits:  sim.totalRequiredCredits,
				AvailableCredits: sim.availableCredits,
			})
		case errors.Is(err, auth.ErrGuestQuotaExceeded):
			writeJSON(w, http.StatusPaymentRequired, billing.APIError{
				Error: "今日免费体验配额已用完，登录后即可获得新手积分继续生成",
				Code:  billing.DenialGuestQuotaExceeded,
			})
		case errors.Is(err, billing.ErrSubQuotaExceeded):
			writeJSON(w, http.StatusPaymentRequired, billing.APIError{
				Error: "当月订阅配额已用完，请刷新重试",
				Code:  billing.DenialInsufficientCredits,
			})
		default:
			writeErr(w, http.StatusInternalServerError, "创建批量任务失败: "+err.Error())
		}
		return
	}

	// Step 3: 释放锁后写入埋点、自动标记赛后提醒为 rendered，并启动单个共享 analyzeBatch 协程。
	createdByIdx := make(map[int]*Job, len(createdJobs))
	newJobIDs := make([]string, 0, len(createdJobs))
	for i, j := range createdJobs {
		createdByIdx[newItemIndices[i]] = j
		newJobIDs = append(newJobIDs, j.ID)
		s.recordJobSubmitEvent(r, j)
	}
	s.markWatchRendered(r, req.MatchID)

	batchAnalyzeOpts := opts.Normalize()
	if len(batchAnalyzeOpts.CustomClips) > 0 {
		batchAnalyzeOpts.ClipSource = effectiveClipSource
	}
	go s.analyzeBatch(newJobIDs, req.MatchID, req.Steam32ID, batchAnalyzeOpts, req.Force)

	respJobs := make([]map[string]any, 0, len(sim.items))
	for idx, it := range sim.items {
		if it.reused {
			respJobs = append(respJobs, buildBatchJobRespItem(it.existingJob, true, s.AuthEnabled))
		} else {
			respJobs = append(respJobs, buildBatchJobRespItem(createdByIdx[idx], false, s.AuthEnabled))
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"batch_id":           batchID,
		"total_cost_credits": sim.totalCostCredits,
		"jobs":               respJobs,
	})
}

func buildBatchJobRespItem(job *Job, reused bool, authEnabled bool) map[string]any {
	cost := job.CostCredits
	if reused {
		cost = 0
	}
	item := map[string]any{
		"job_id":         job.ID,
		"status":         job.Status,
		"template_id":    job.TemplateID,
		"render_options": job.RenderOptions,
		"reused":         reused,
	}
	if job.BatchID != "" {
		item["batch_id"] = job.BatchID
	}
	if authEnabled {
		item["priority"] = job.Priority
		item["cost_credits"] = cost
		item["billing_state"] = job.BillingState
		item["share_token"] = job.ShareToken
	}
	return item
}

// analyzeBatch 对批量新建任务共享一次 .dem 下载与解析（或复用有效非空预览缓存）。
// 预览缓存命中跳过信号量；下载走 downloadSlots；仅回放解析占用单次 analyzeSlots。
// 逐个子任务独立容错：某个子任务返回 ErrNotAnalyzing 时不影响兄弟任务继续推进。
func (s *Server) analyzeBatch(jobIDs []string, matchID, steam32ID int64, opts *RenderOptions, force bool) {
	if len(jobIDs) == 0 {
		return
	}

	activeIDs := make([]string, len(jobIDs))
	copy(activeIDs, jobIDs)

	failAll := func(msg string) {
		for _, jid := range activeIDs {
			s.logger().Warn("batch job analyze failed", "job_id", jid, "reason", msg)
			if err := s.Store.SetError(jid, msg); err != nil {
				if !errors.Is(err, ErrNotAnalyzing) {
					s.logger().Warn("batch job set error failed", "job_id", jid, "error", err)
				}
				continue
			}
			s.emitJobTerminal(jid, StatusFailed, msg)
		}
	}

	setStageAll := func(stage string, progress int, detail string) bool {
		next := make([]string, 0, len(activeIDs))
		for _, jid := range activeIDs {
			if err := s.Store.SetStageWithDetail(jid, stage, progress, detail); err != nil {
				if errors.Is(err, ErrNotAnalyzing) {
					s.logger().Warn("batch job left analyzing state, skipping sibling", "job_id", jid, "stage", stage)
					continue
				}
				s.logger().Warn("batch job set stage failed", "job_id", jid, "stage", stage, "error", err)
			}
			next = append(next, jid)
		}
		activeIDs = next
		return len(activeIDs) > 0
	}

	var (
		h                *analyzer.Highlights
		demPath          string
		usedPreviewCache bool
	)

	// 预览缓存直通加速（无需竞争 downloadSlots / analyzeSlots）
	if !force && (opts == nil || len(opts.CustomClips) == 0) {
		if prev, perr := s.Store.GetValidPreview(matchID, steam32ID, time.Now()); perr == nil && prev != nil && prev.Highlights != nil {
			candDem := prev.ReplayPath
			if candDem == "" {
				candDem = s.Store.DemPath(matchID)
			}
			if ok, _ := replay.IsCompleteDem(candDem); ok {
				h = prev.Highlights
				demPath = candDem
				usedPreviewCache = true
			}
		}
	}

	var customClips []analyzer.CustomClipInput
	if opts != nil && len(opts.CustomClips) > 0 {
		customClips = toAnalyzerCustomClips(opts.CustomClips)
	}

	if !usedPreviewCache {
		if !setStageAll("fetching_replay", 3, "准备拉取官方回放") {
			return
		}
		replayURL, fetchedPath, size, err := s.fetchReplayDedup(matchID, func(stage string, subPct int, detail string) {
			for _, jid := range activeIDs {
				_ = s.Store.SetStageWithDetail(jid, stage, mapFetchProgressToAnalyzePct(stage, subPct), detail)
			}
		})
		if err != nil {
			failAll("拉取回放失败: " + err.Error())
			return
		}
		demPath = fetchedPath
		s.logger().Info("batch replay ready", "jobs", len(activeIDs), "dem_path", demPath, "size", replay.HumanSize(size))

		if len(s.analyzeSlots) >= cap(s.analyzeSlots) {
			if !setStageAll("analyze_queued", 43, "回放已下载就绪，排队等待解析战斗日志") {
				return
			}
		}
		s.analyzeSlots <- struct{}{}
		parsed, parseErr := func() (*analyzer.Highlights, error) {
			defer func() { <-s.analyzeSlots }()
			if !setStageAll(analyzer.StageParsing, 45, "正在解析整场战斗日志") {
				return nil, ErrNotAnalyzing
			}
			parseFn := s.parseFile
			if parseFn == nil {
				parseFn = analyzer.ParseFile
			}
			return parseFn(demPath, analyzer.Options{
				MatchID:     matchID,
				Steam32ID:   steam32ID,
				ReplayURL:   replayURL,
				CustomClips: customClips,
				Progress: func(stage string, pct int) {
					detail := ""
					switch stage {
					case analyzer.StageOpening:
						detail = "正在打开回放文件"
					case analyzer.StageParsing:
						detail = fmt.Sprintf("正在逐帧解析战斗日志（%d%%）", pct)
					case analyzer.StageDetecting:
						detail = "正在筛选高光时刻并生成镜头计划"
					}
					for _, jid := range activeIDs {
						_ = s.Store.SetStageWithDetail(jid, stage, 45+pct*50/100, detail)
					}
				},
			})
		}()
		if errors.Is(parseErr, ErrNotAnalyzing) {
			return
		}
		if parseErr != nil {
			failAll("解析回放失败: " + parseErr.Error())
			return
		}
		h = parsed
	}

	if h == nil {
		failAll("解析回放失败: 解析结果为空")
		return
	}
	analyzer.NormalizeHighlightsCameras(h)
	// 无论是否命中预览缓存，均必须强制校验 len(h.Clips) == 0，绝不把 0 片段推进 ready_to_render。
	if len(h.Clips) == 0 {
		if len(customClips) > 0 {
			failAll(fmt.Sprintf("比赛 %d 的自定义片段均无效，未生成可渲染片段", matchID))
		} else {
			failAll(fmt.Sprintf("玩家 %d 在比赛 %d 中没有识别到三杀/四杀/暴走/抢盾高光", steam32ID, matchID))
		}
		return
	}

	for _, jid := range activeIDs {
		if err := s.Store.SetReadyToRender(jid, h, demPath); err != nil {
			if errors.Is(err, ErrNotAnalyzing) {
				s.logger().Warn("batch job left analyzing state before SetReadyToRender, skipping sibling", "job_id", jid)
				continue
			}
			errMsg := "保存高光失败: " + err.Error()
			s.logger().Warn("batch job SetReadyToRender failed", "job_id", jid, "error", err)
			if serr := s.Store.SetError(jid, errMsg); serr == nil {
				s.emitJobTerminal(jid, StatusFailed, errMsg)
			}
			continue
		}
		s.logger().Info("batch job ready_to_render", "job_id", jid, "clips", len(h.Clips), "hero", h.HeroName, "slot", h.PlayerSlot)
	}
}
