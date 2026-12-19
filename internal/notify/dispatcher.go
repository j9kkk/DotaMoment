package notify

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	maxThingRunes  = 20
	maxPhraseRunes = 5
)

var beijingLoc = time.FixedZone("CST", 8*3600)

// JobTerminalEvent 描述任务进入终态（done / failed）时的订阅推送上下文（对齐 docs/phase3-spec.md §2.1.3）。
type JobTerminalEvent struct {
	JobID       string
	MatchID     int64
	Status      string // "done" | "failed"
	HeroCN      string
	KDA         string
	TemplateID  string
	ShareToken  string
	Reason      string
	CompletedAt time.Time
}

// Dispatcher 负责在任务终态事务提交并释放互斥锁后，非阻塞异步派发订阅消息。
// 内部通过 mu 保护 closed 与 wg.Add(1)，防止优雅停机阶段与后台协程触发 WaitGroup 竞态或访库错误。
type Dispatcher struct {
	store  *Store
	sender Sender
	cfg    Config
	logger *slog.Logger
	sem    chan struct{}

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// NewDispatcher 构造异步订阅消息派发器。
func NewDispatcher(store *Store, sender Sender, cfg Config, logger *slog.Logger) *Dispatcher {
	if logger == nil {
		logger = slog.Default()
	}
	if sender == nil {
		sender = NewNoopSender("nil sender", logger)
	}
	return &Dispatcher{
		store:  store,
		sender: sender,
		cfg:    cfg,
		logger: logger,
		sem:    make(chan struct{}, cfg.EffectiveMaxConcurrency()),
	}
}

// Provider 返回当前实际生效的推送通道名称（"sandbox" / "wechat" / "noop"）。
func (d *Dispatcher) Provider() string {
	if d == nil {
		return ""
	}
	if d.sender != nil {
		return d.sender.Provider()
	}
	return d.cfg.EffectiveProvider()
}

// DefaultTemplateID 返回当前配置的默认订阅模板 ID（sandbox 模式下自动回落 DefaultSandboxTemplateID）。
func (d *Dispatcher) DefaultTemplateID() string {
	if d == nil {
		return ""
	}
	return d.cfg.EffectiveTemplateID()
}

// DispatchJobTerminal 非阻塞触发指定任务的终态订阅推送；若 Dispatcher 已 Close 则直接 no-op。
func (d *Dispatcher) DispatchJobTerminal(ev JobTerminalEvent) {
	if d == nil || d.store == nil || strings.TrimSpace(ev.JobID) == "" {
		return
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.wg.Add(1)
	d.mu.Unlock()

	go d.run(ev)
}

func (d *Dispatcher) run(ev JobTerminalEvent) {
	defer d.wg.Done()

	d.sem <- struct{}{}
	defer func() { <-d.sem }()

	ctx, cancel := context.WithTimeout(context.Background(), d.cfg.EffectiveSendTimeout())
	defer cancel()

	subs, err := d.store.ListPendingByJob(ev.JobID)
	if err != nil {
		d.logger.Warn("notify dispatch list pending subscriptions failed",
			"job_id", ev.JobID,
			"error", err,
		)
		return
	}
	if len(subs) == 0 {
		return
	}

	mpState := d.cfg.EffectiveMiniProgramState()
	for _, sub := range subs {
		msg := buildSubscribeMessage(sub, ev, mpState)
		if sendErr := d.sender.Send(ctx, msg); sendErr != nil {
			d.logger.Warn("notify subscribe message send failed",
				"job_id", ev.JobID,
				"subscription_id", sub.ID,
				"provider", d.Provider(),
				"error", sendErr,
			)
			if markErr := d.store.MarkFailed(sub.ID, sendErr.Error()); markErr != nil {
				d.logger.Warn("notify mark subscription failed error",
					"subscription_id", sub.ID,
					"error", markErr,
				)
			}
			continue
		}
		if markErr := d.store.MarkSent(sub.ID, time.Now().UTC()); markErr != nil {
			d.logger.Warn("notify mark subscription sent error",
				"subscription_id", sub.ID,
				"error", markErr,
			)
		}
	}
}

// Wait 阻塞等待当前在途的异步推送协程全部排空，但不关闭派发器（便于测试中间态断言）。
func (d *Dispatcher) Wait() {
	if d == nil {
		return
	}
	d.wg.Wait()
}

// Close 幂等标记派发器关闭并等待全部在途推送排空；应在主进程 store.Close() 之前调用。
func (d *Dispatcher) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.wg.Wait()
}

func buildSubscribeMessage(sub *JobSubscription, ev JobTerminalEvent, mpState string) SubscribeMessage {
	page := strings.TrimSpace(sub.PagePath)
	if page == "" {
		page = defaultPagePath(ev.JobID, ev.ShareToken)
	}

	title := "Dota 2 高光集锦"
	if hero := strings.TrimSpace(ev.HeroCN); hero != "" {
		title = hero + " 高光集锦"
	} else if ev.MatchID > 0 {
		title = fmt.Sprintf("比赛 %d 高光集锦", ev.MatchID)
	}

	status := strings.ToLower(strings.TrimSpace(ev.Status))
	phrase := "已生成"
	remark := "成片已就绪 · 点击观看"
	if status == "done" {
		if kda := strings.TrimSpace(ev.KDA); kda != "" {
			remark = fmt.Sprintf("KDA %s · 点击观看", kda)
		}
	} else {
		phrase = "生成失败"
		if reason := strings.TrimSpace(ev.Reason); reason != "" {
			remark = reason
		} else {
			remark = "渲染异常，请稍后重试"
		}
	}

	completedAt := ev.CompletedAt
	if completedAt.IsZero() {
		completedAt = time.Now()
	}

	return SubscribeMessage{
		ToUser:           sub.MPOpenID,
		TemplateID:       sub.TemplateID,
		Page:             page,
		MiniProgramState: mpState,
		Lang:             "zh_CN",
		Data: map[string]SubscribeField{
			"thing1":  {Value: truncateRunes(title, maxThingRunes)},
			"phrase2": {Value: truncateRunes(phrase, maxPhraseRunes)},
			"thing3":  {Value: truncateRunes(remark, maxThingRunes)},
			"time4":   {Value: completedAt.In(beijingLoc).Format("2006-01-02 15:04")},
		},
	}
}

func defaultPagePath(jobID, shareToken string) string {
	base := "pages/share/index?id=" + url.QueryEscape(strings.TrimSpace(jobID))
	if tok := strings.TrimSpace(shareToken); tok != "" {
		base += "&t=" + url.QueryEscape(tok)
	}
	return base
}
