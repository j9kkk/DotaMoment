import { Cpu, Database } from 'lucide-react';
import type { AdminMetricsSummary, AdminOverview, AdminWorkerItem } from '../../types/api';
import { fmtISOTime } from '../../utils/format';
import { CAPABILITY_LABELS, fmtBytesGiB } from './adminUtils';

interface AdminWorkersAndMetricsProps {
  overview: AdminOverview;
  workersList: AdminWorkerItem[];
  metricsSummary: AdminMetricsSummary | null;
  backupRunning: boolean;
  onTriggerBackup: () => void;
}

export function AdminWorkersAndMetrics({
  overview,
  workersList,
  metricsSummary,
  backupRunning,
  onTriggerBackup,
}: AdminWorkersAndMetricsProps) {
  return (
    <>
      <section className="card" aria-label="渲染节点健康观测" data-testid="admin-workers-panel">
        <div className="card-title">
          <span className="inline-flex items-center gap-2">
            <Cpu className="h-4 w-4 text-[#38bdf8]" />
            Worker 节点健康观测
          </span>
          <span className="hint">
            在线 {overview.active_workers} 台 · 已登记 {workersList.length} 台
          </span>
        </div>
        {workersList.length === 0 ? (
          <div className="text-xs text-white/55">
            暂无已上报心跳的渲染节点（当渲染 Worker 启动并领单/报活后自动显示节点明细）。
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
            {workersList.map((w) => {
              const isOnline = typeof w.online === 'boolean' ? w.online : w.status === 'online';
              const capKey = w.capability || 'full';
              const capLabel = CAPABILITY_LABELS[capKey] || capKey;
              return (
                <div
                  key={w.worker_id}
                  data-testid={`worker-node-${w.worker_id}`}
                  className="flex items-center justify-between gap-3 rounded-xl border border-white/10 bg-[#090b10] px-3.5 py-2.5 text-xs"
                >
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="mono truncate font-bold text-white">{w.worker_id}</span>
                      <span className={`pill ${isOnline ? 'ok' : 'bad'}`}>
                        {isOnline ? '在线' : '离线'}
                      </span>
                      {w.capability && (
                        <span
                          className={`pill ${capKey === 'compose_only' ? 'info' : 'neutral'}`}
                          data-testid={`worker-cap-${w.worker_id}`}
                        >
                          {capLabel}
                        </span>
                      )}
                    </div>
                    <div className="mt-1 text-[11px] text-white/55">
                      最后心跳：{fmtISOTime(w.last_seen_at)}
                    </div>
                  </div>
                  {typeof w.jobs_claimed === 'number' && (
                    <span className="pill neutral shrink-0 dm-tnum">
                      已领单 {w.jobs_claimed}
                    </span>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      {metricsSummary && typeof metricsSummary.master_hit_rate_pct === 'number' && (
        <section
          className="card"
          aria-label="近 24 小时渲染性能与热备状态"
          data-testid="admin-metrics-summary"
        >
          <div className="card-title">
            <span className="inline-flex items-center gap-2">
              <Database className="h-4 w-4 text-[#f59e0b]" />
              24h 渲染性能与数据热备
            </span>
            <button
              type="button"
              className="dm-btn secondary sm"
              disabled={backupRunning}
              onClick={onTriggerBackup}
              data-testid="admin-trigger-backup-btn"
            >
              {backupRunning ? '热备中…' : '立即在线热备'}
            </button>
          </div>
          <div className="grid grid-cols-2 gap-2.5 text-xs sm:grid-cols-4">
            <div className="rounded-xl border border-white/10 bg-[#090b10] px-3 py-2.5">
              <div className="text-white/55">母带复用率 (24h)</div>
              <div className="mt-1 text-base font-bold text-white dm-tnum">
                {(metricsSummary.master_hit_rate_pct ?? 0).toFixed(1)}%
              </div>
              <div className="text-[11px] text-white/50">
                命中 {metricsSummary.master_hits_24h ?? 0} / 冷录{' '}
                {metricsSummary.master_misses_24h ?? 0}
              </div>
            </div>
            <div className="rounded-xl border border-white/10 bg-[#090b10] px-3 py-2.5">
              <div className="text-white/55">中位耗时（冷录 / 复用）</div>
              <div className="mt-1 text-base font-bold text-white dm-tnum">
                {metricsSummary.median_render_cold_sec ?? 0}s /{' '}
                {metricsSummary.median_render_reuse_sec ?? 0}s
              </div>
              <div className="text-[11px] text-white/50">
                解析中位 {metricsSummary.median_analyze_sec ?? 0}s
              </div>
            </div>
            <div className="rounded-xl border border-white/10 bg-[#090b10] px-3 py-2.5">
              <div className="text-white/55">磁盘可用 / OpenDota 429</div>
              <div className="mt-1 text-base font-bold text-white dm-tnum">
                {fmtBytesGiB(metricsSummary.disk_free_bytes ?? 0)}
              </div>
              <div className="text-[11px] text-white/50">
                429 计数：{metricsSummary.process_metrics?.opendota_429_total ?? 0}
              </div>
            </div>
            <div className="rounded-xl border border-white/10 bg-[#090b10] px-3 py-2.5">
              <div className="text-white/55">SQLite 在线热备</div>
              <div className="mt-1 text-sm font-bold text-white">
                {metricsSummary.backup?.last_success_at
                  ? fmtISOTime(metricsSummary.backup.last_success_at)
                  : '尚未执行'}
              </div>
              <div className="text-[11px] text-white/50">
                成功 {metricsSummary.backup?.total_success ?? 0} · 失败{' '}
                {metricsSummary.backup?.total_failures ?? 0}
              </div>
            </div>
          </div>
        </section>
      )}
    </>
  );
}
