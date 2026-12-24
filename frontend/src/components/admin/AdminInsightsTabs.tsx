import { Loader2 } from 'lucide-react';
import type { AuditLogEntry, FunnelReport, TemplatePerfItem } from '../../types/api';
import { fmtISOTime } from '../../utils/format';
import {
  AUDIT_ACTION_LABELS,
  PAGE_SIZE,
  PaginationBar,
  SOURCE_LABELS,
  auditResultPillClass,
  fmtRate,
} from './adminUtils';

export function AdminFunnelTab({
  funnel,
  funnelDays,
  funnelLoading,
  funnelError,
  maxFunnelActors,
  sortedTemplates,
  templateNameMap,
  onDaysChange,
  onRetry,
}: {
  funnel: FunnelReport | null;
  funnelDays: 7 | 30;
  funnelLoading: boolean;
  funnelError: string;
  maxFunnelActors: number;
  sortedTemplates: TemplatePerfItem[];
  templateNameMap: Record<string, string>;
  onDaysChange: (days: 7 | 30) => void;
  onRetry: () => void;
}) {
  return (
    <div className="funnel-panel" data-testid="admin-funnel-panel">
      <section className="card">
        <div className="funnel-toolbar">
          <div>
            <div className="card-title" style={{ marginBottom: 4 }}>
              <span>核心 7 步转化漏斗</span>
              {funnel && (
                <span className="pill info">
                  {funnel.from_day} 至 {funnel.to_day}
                </span>
              )}
              {funnelLoading && (
                <span
                  className="pill gold inline-flex items-center gap-1"
                  data-testid="funnel-loading-indicator"
                >
                  <Loader2 className="h-3 w-3 animate-spin" />
                  正在加载近 {funnelDays} 天数据…
                </span>
              )}
            </div>
            <div className="funnel-meta">
              按独立用户 / 匿名会话去重统计，追踪从访问曝光到订单成交的全链路转化率。
              {funnel?.generated_at ? ` · 生成于 ${fmtISOTime(funnel.generated_at)}` : ''}
            </div>
          </div>
          <div className="funnel-range-group" role="group" aria-label="转化漏斗时间窗口">
            <button
              type="button"
              className={`filter-tab${funnelDays === 7 ? ' active' : ''}`}
              aria-pressed={funnelDays === 7}
              disabled={funnelLoading}
              onClick={() => onDaysChange(7)}
            >
              近 7 天
            </button>
            <button
              type="button"
              className={`filter-tab${funnelDays === 30 ? ' active' : ''}`}
              aria-pressed={funnelDays === 30}
              disabled={funnelLoading}
              onClick={() => onDaysChange(30)}
            >
              近 30 天
            </button>
          </div>
        </div>

        {funnelError && (
          <div className="notice error" role="alert">
            <span>{funnelError}</span>
            <button type="button" className="dm-btn secondary sm" onClick={onRetry}>
              重试
            </button>
          </div>
        )}

        {funnelLoading && !funnel ? (
          <div className="empty">正在加载转化漏斗数据…</div>
        ) : !funnel ? (
          <div className="empty">暂无漏斗统计数据。</div>
        ) : (
          <div
            className={`funnel-steps transition-opacity${funnelLoading ? ' opacity-60' : ''}`}
            aria-label="7步转化漏斗"
          >
            {(funnel.steps || []).map((step, idx) => {
              const pct =
                step.distinct_actors > 0
                  ? Math.max(4, Math.min(100, (step.distinct_actors / maxFunnelActors) * 100))
                  : 0;
              return (
                <div
                  key={step.key}
                  className="funnel-step-row"
                  data-testid={`funnel-step-${step.key}`}
                >
                  <div className="funnel-step-head">
                    <div className="funnel-step-title">
                      <span className="funnel-step-index">{String(idx + 1).padStart(2, '0')}</span>
                      <span className="funnel-step-label">{step.label}</span>
                      <span className="funnel-step-key mono">{step.key}</span>
                    </div>
                    <div className="funnel-step-metrics">
                      <span className="funnel-metric">
                        独立人数 <strong>{step.distinct_actors}</strong>
                      </span>
                      <span className="funnel-metric">
                        事件数 <strong>{step.count}</strong>
                      </span>
                      <span className="pill info funnel-rate-pill">
                        步进 {fmtRate(step.step_conversion_rate)}
                      </span>
                      <span className="pill gold funnel-rate-pill">
                        累计 {fmtRate(step.total_conversion_rate)}
                      </span>
                    </div>
                  </div>
                  <div className="funnel-bar-track" aria-hidden="true">
                    <div
                      className={`funnel-bar-fill step-${idx + 1}`}
                      style={{ width: `${pct.toFixed(2)}%` }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {funnel && (
        <>
          <section className="card">
            <div className="card-title">
              <span>渠道来源分布</span>
              <span className="hint">Web / 微信小程序 / 分享页裂变对比</span>
            </div>
            {funnel.sources && funnel.sources.length > 0 ? (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>渠道来源</th>
                      <th>总事件数</th>
                      <th>独立人数</th>
                      <th>提交渲染</th>
                      <th>分享打开</th>
                      <th>成交订单</th>
                    </tr>
                  </thead>
                  <tbody>
                    {funnel.sources.map((src) => (
                      <tr key={src.source}>
                        <td>
                          <span>{SOURCE_LABELS[src.source] || src.source}</span>{' '}
                          <span className="pill neutral mono">{src.source}</span>
                        </td>
                        <td className="num">{src.events}</td>
                        <td className="num">
                          <strong>{src.distinct_actors}</strong>
                        </td>
                        <td className="num">{src.job_submits}</td>
                        <td className="num">{src.share_opens}</td>
                        <td className="num">{src.paid_orders}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <div className="empty">该周期内暂无渠道来源数据。</div>
            )}
          </section>

          <section className="card">
            <div className="card-title">
              <span>模板转化表现排行</span>
              <span className="hint">按提交渲染量排序 · 含成片率与归因订单</span>
            </div>
            {sortedTemplates.length > 0 ? (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>模板名称</th>
                      <th>提交数</th>
                      <th>出片数</th>
                      <th>出片率</th>
                      <th>分享打开数</th>
                      <th>归因成交订单</th>
                    </tr>
                  </thead>
                  <tbody>
                    {sortedTemplates.map((tpl) => {
                      const doneRate = tpl.submits > 0 ? tpl.done / tpl.submits : 0;
                      const cnName = templateNameMap[tpl.template_id];
                      return (
                        <tr key={tpl.template_id}>
                          <td>
                            {cnName ? (
                              <>
                                <div className="font-semibold text-white">{cnName}</div>
                                <div className="field-help mono">{tpl.template_id}</div>
                              </>
                            ) : (
                              <span className="mono">{tpl.template_id}</span>
                            )}
                          </td>
                          <td className="num">
                            <strong>{tpl.submits}</strong>
                          </td>
                          <td className="num">{tpl.done}</td>
                          <td className="num">{fmtRate(doneRate)}</td>
                          <td className="num">{tpl.share_opens}</td>
                          <td className="num">{tpl.paid_orders}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ) : (
              <div className="empty">该周期内暂无模板提交与转化数据。</div>
            )}
          </section>

          <section className="card">
            <div className="card-title">
              <span>每日趋势明细</span>
              <span className="hint">UTC+8 自然日统计</span>
            </div>
            {funnel.daily && funnel.daily.length > 0 ? (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>日期</th>
                      <th>访问曝光</th>
                      <th>查战绩</th>
                      <th>提交渲染</th>
                      <th>成片交付</th>
                      <th>分享打开</th>
                      <th>账号注册</th>
                      <th>订单成交</th>
                    </tr>
                  </thead>
                  <tbody>
                    {funnel.daily.map((d) => (
                      <tr key={d.day}>
                        <td className="mono">{d.day}</td>
                        <td className="num">{d.page_views}</td>
                        <td className="num">{d.recent_lookups}</td>
                        <td className="num">{d.job_submits}</td>
                        <td className="num">{d.job_done}</td>
                        <td className="num">{d.share_opens}</td>
                        <td className="num">{d.registers}</td>
                        <td className="num">
                          <strong>{d.paid_orders}</strong>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <div className="empty">该周期内暂无每日趋势数据。</div>
            )}
          </section>
        </>
      )}
    </div>
  );
}

export function AdminAuditTab({
  auditLogs,
  auditTotal,
  auditPage,
  auditLoading,
  auditError,
  auditActionFilter,
  auditUserFilter,
  onActionFilterChange,
  onUserFilterChange,
  onPageChange,
  onRefresh,
}: {
  auditLogs: AuditLogEntry[];
  auditTotal: number;
  auditPage: number;
  auditLoading: boolean;
  auditError: string;
  auditActionFilter: string;
  auditUserFilter: string;
  onActionFilterChange: (action: string) => void;
  onUserFilterChange: (uid: string) => void;
  onPageChange: (nextPage: number) => void;
  onRefresh: () => void;
}) {
  return (
    <section className="card" data-testid="admin-audit-panel">
      <div className="card-title" style={{ flexWrap: 'wrap', gap: 10 }}>
        <span>安全审计日志（共 {auditTotal} 条）</span>
        <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
          <select
            aria-label="按审计动作筛选"
            style={{ width: 170 }}
            value={auditActionFilter}
            onChange={(e) => onActionFilterChange(e.target.value)}
          >
            <option value="">全部动作</option>
            {Object.entries(AUDIT_ACTION_LABELS).map(([key, label]) => (
              <option key={key} value={key}>
                {label} ({key})
              </option>
            ))}
          </select>
          <input
            aria-label="按用户 ID 筛选审计日志"
            style={{ width: 200 }}
            value={auditUserFilter}
            onChange={(e) => onUserFilterChange(e.target.value)}
            placeholder="筛选 user_id"
          />
          <button
            type="button"
            className="dm-btn secondary sm"
            disabled={auditLoading}
            onClick={onRefresh}
          >
            刷新日志
          </button>
        </div>
      </div>

      {auditError && (
        <div className="notice error" role="alert">
          <span>{auditError}</span>
          <button type="button" className="dm-btn secondary sm" onClick={onRefresh}>
            重试
          </button>
        </div>
      )}

      {auditLoading && auditLogs.length === 0 ? (
        <div className="empty">正在加载安全审计日志…</div>
      ) : auditLogs.length === 0 ? (
        <div className="empty">暂无匹配的安全审计记录。</div>
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>时间</th>
                <th>动作</th>
                <th>结果</th>
                <th>操作者</th>
                <th>目标用户</th>
                <th>客户端 IP</th>
                <th>详情</th>
              </tr>
            </thead>
            <tbody>
              {auditLogs.map((log) => (
                <tr key={log.id}>
                  <td className="num">{fmtISOTime(log.created_at)}</td>
                  <td>
                    <div>{AUDIT_ACTION_LABELS[log.action] || log.action}</div>
                    <div className="field-help mono">{log.action}</div>
                  </td>
                  <td>
                    <span className={`pill ${auditResultPillClass(log.result)}`}>{log.result}</span>
                  </td>
                  <td className="mono">{log.actor_id || '—'}</td>
                  <td className="mono">{log.target_user_id || '—'}</td>
                  <td className="mono">{log.client_ip || '—'}</td>
                  <td>{log.detail || '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <PaginationBar
        page={auditPage}
        pageSize={PAGE_SIZE}
        total={auditTotal}
        loading={auditLoading}
        testId="audit"
        onPageChange={onPageChange}
      />
    </section>
  );
}
