import { Copy, Plus, Ticket } from 'lucide-react';
import React, { useState } from 'react';
import type { AdminCreatePromoRequest, PromoCodeItem } from '../../types/api';
import { copyText, fmtISOTime } from '../../utils/format';
import { PAGE_SIZE, PaginationBar } from './adminUtils';

export function AdminPromosTab({
  promos,
  promosTotal,
  promosPage,
  promosLoading,
  onPageChange,
  onCreatePromos,
  onTogglePromoStatus,
}: {
  promos: PromoCodeItem[];
  promosTotal: number;
  promosPage: number;
  promosLoading: boolean;
  onPageChange: (nextPage: number) => void;
  onCreatePromos: (req: AdminCreatePromoRequest) => Promise<PromoCodeItem[]>;
  onTogglePromoStatus: (promo: PromoCodeItem) => Promise<void>;
}) {
  const [mode, setMode] = useState<'single' | 'batch'>('single');
  const [code, setCode] = useState('');
  const [prefix, setPrefix] = useState('DOTA');
  const [count, setCount] = useState('5');
  const [rewardKind, setRewardKind] = useState<'credits' | 'trial_sub'>('credits');
  const [creditsAmount, setCreditsAmount] = useState('30');
  const [trialDays, setTrialDays] = useState('7');
  const [trialQuota, setTrialQuota] = useState('10');
  const [maxUses, setMaxUses] = useState('100');
  const [perUserLimit, setPerUserLimit] = useState('1');
  const [campaign, setCampaign] = useState('');
  const [expiresAt, setExpiresAt] = useState('');
  const [note, setNote] = useState('');

  const [creating, setCreating] = useState(false);
  const [createErr, setCreateErr] = useState('');
  const [createdBatch, setCreatedBatch] = useState<PromoCodeItem[]>([]);
  const [updatingId, setUpdatingId] = useState<string | null>(null);
  const [copiedCode, setCopiedCode] = useState('');

  const handleSubmit = async (ev: React.FormEvent) => {
    ev.preventDefault();
    setCreateErr('');

    const maxUsesNum = Math.max(1, Math.round(Number(maxUses) || 1));
    const perUserNum = Math.max(1, Math.round(Number(perUserLimit) || 1));

    const req: AdminCreatePromoRequest = {
      reward_kind: rewardKind,
      max_uses: maxUsesNum,
      per_user_limit: perUserNum,
      campaign: campaign.trim() || undefined,
      expires_at: expiresAt.trim() || undefined,
      note: note.trim() || undefined,
    };

    if (mode === 'single') {
      const cleanCode = code.trim().toUpperCase();
      if (!cleanCode) {
        setCreateErr('单码创建请填写自定义活动码（或切换批量生成）');
        return;
      }
      req.code = cleanCode;
    } else {
      const batchCount = Math.max(1, Math.min(50, Math.round(Number(count) || 1)));
      req.prefix = prefix.trim().toUpperCase() || 'DM';
      req.count = batchCount;
    }

    if (rewardKind === 'credits') {
      const amt = Math.round(Number(creditsAmount) || 0);
      if (amt <= 0) {
        setCreateErr('赠送积分必须为正整数');
        return;
      }
      req.credits_amount = amt;
    } else {
      const days = Math.round(Number(trialDays) || 0);
      const quota = Math.round(Number(trialQuota) || 0);
      if (days <= 0 || quota <= 0) {
        setCreateErr('体验会员天数与免扣次数均须大于 0');
        return;
      }
      req.trial_days = days;
      req.trial_quota = quota;
    }

    setCreating(true);
    try {
      const items = await onCreatePromos(req);
      setCreatedBatch(items);
      if (mode === 'single') setCode('');
    } catch (e) {
      setCreateErr(e instanceof Error ? e.message : '创建活动码失败');
    } finally {
      setCreating(false);
    }
  };

  const handleToggle = async (promo: PromoCodeItem) => {
    if (updatingId !== null) return;
    setUpdatingId(promo.id);
    try {
      await onTogglePromoStatus(promo);
    } finally {
      setUpdatingId(null);
    }
  };

  const handleCopy = async (text: string) => {
    const ok = await copyText(text);
    if (ok) {
      setCopiedCode(text);
      window.setTimeout(() => setCopiedCode(''), 1800);
    }
  };

  return (
    <div className="space-y-4" data-testid="admin-promos-panel">
      {/* 新建 / 批量生成活动码 */}
      <section className="card !mb-0">
        <div className="card-title">
          <span className="inline-flex items-center gap-2">
            <Ticket className="h-4 w-4 text-[#f0b849]" />
            生成活动码 / 福利码
          </span>
          <div className="flex items-center gap-1.5">
            <button
              type="button"
              className={`filter-tab !py-1 !text-xs${mode === 'single' ? ' active' : ''}`}
              onClick={() => setMode('single')}
            >
              单码创建
            </button>
            <button
              type="button"
              className={`filter-tab !py-1 !text-xs${mode === 'batch' ? ' active' : ''}`}
              onClick={() => setMode('batch')}
            >
              批量生成
            </button>
          </div>
        </div>

        <form className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4" onSubmit={(e) => void handleSubmit(e)}>
          {mode === 'single' ? (
            <label className="text-xs text-white/75">
              <span>活动码</span>
              <input
                aria-label="活动码"
                value={code}
                onChange={(e) => setCode(e.target.value)}
                placeholder="如 DOTA2026"
                className="mono mt-1 uppercase"
              />
            </label>
          ) : (
            <>
              <label className="text-xs text-white/75">
                <span>批次前缀</span>
                <input
                  aria-label="批次前缀"
                  value={prefix}
                  onChange={(e) => setPrefix(e.target.value)}
                  placeholder="如 BILI"
                  className="mono mt-1 uppercase"
                />
              </label>
              <label className="text-xs text-white/75">
                <span>生成数量 (1–50)</span>
                <input
                  aria-label="生成数量"
                  type="number"
                  min={1}
                  max={50}
                  value={count}
                  onChange={(e) => setCount(e.target.value)}
                  className="mt-1 dm-tnum"
                />
              </label>
            </>
          )}

          <label className="text-xs text-white/75">
            <span>奖励类型</span>
            <select
              aria-label="奖励类型"
              value={rewardKind}
              onChange={(e) => setRewardKind(e.target.value as 'credits' | 'trial_sub')}
              className="mt-1"
            >
              <option value="credits">赠送积分</option>
              <option value="trial_sub">体验创作者会员</option>
            </select>
          </label>

          {rewardKind === 'credits' ? (
            <label className="text-xs text-white/75">
              <span>赠送积分</span>
              <input
                aria-label="赠送积分"
                type="number"
                min={1}
                value={creditsAmount}
                onChange={(e) => setCreditsAmount(e.target.value)}
                className="mt-1 dm-tnum"
              />
            </label>
          ) : (
            <>
              <label className="text-xs text-white/75">
                <span>体验天数</span>
                <input
                  aria-label="体验天数"
                  type="number"
                  min={1}
                  value={trialDays}
                  onChange={(e) => setTrialDays(e.target.value)}
                  className="mt-1 dm-tnum"
                />
              </label>
              <label className="text-xs text-white/75">
                <span>免扣额度次数</span>
                <input
                  aria-label="免扣额度次数"
                  type="number"
                  min={1}
                  value={trialQuota}
                  onChange={(e) => setTrialQuota(e.target.value)}
                  className="mt-1 dm-tnum"
                />
              </label>
            </>
          )}

          <label className="text-xs text-white/75">
            <span>总可用次数</span>
            <input
              aria-label="总可用次数"
              type="number"
              min={1}
              value={maxUses}
              onChange={(e) => setMaxUses(e.target.value)}
              className="mt-1 dm-tnum"
            />
          </label>

          <label className="text-xs text-white/75">
            <span>单用户限领</span>
            <input
              aria-label="单用户限领"
              type="number"
              min={1}
              value={perUserLimit}
              onChange={(e) => setPerUserLimit(e.target.value)}
              className="mt-1 dm-tnum"
            />
          </label>

          <label className="text-xs text-white/75">
            <span>活动标识 (Campaign)</span>
            <input
              aria-label="活动标识"
              value={campaign}
              onChange={(e) => setCampaign(e.target.value)}
              placeholder="如 ti2026_launch"
              className="mt-1"
            />
          </label>

          <label className="text-xs text-white/75">
            <span>过期时间（可选 ISO）</span>
            <input
              aria-label="过期时间"
              value={expiresAt}
              onChange={(e) => setExpiresAt(e.target.value)}
              placeholder="2027-01-01T00:00:00Z"
              className="mono mt-1"
            />
          </label>

          <label className="text-xs text-white/75 sm:col-span-2">
            <span>备注</span>
            <input
              aria-label="备注"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder="渠道投放说明"
              className="mt-1"
            />
          </label>

          <div className="flex items-end sm:col-span-2">
            <button
              type="submit"
              className="dm-btn gold w-full sm:w-auto"
              disabled={creating}
              data-testid="admin-create-promo-btn"
            >
              <Plus className="h-4 w-4" />
              {creating ? '生成中…' : mode === 'single' ? '创建活动码' : '批量生成活动码'}
            </button>
          </div>
        </form>

        {createErr && (
          <div className="mt-3 text-xs text-[#ffb3b1]" role="alert">
            {createErr}
          </div>
        )}

        {createdBatch.length > 0 && (
          <div
            className="mt-3 rounded-xl border border-[#30d18d]/30 bg-[#30d18d]/8 p-3 text-xs"
            data-testid="admin-created-promos"
          >
            <div className="mb-1.5 flex items-center justify-between gap-2">
              <strong className="text-[#9df0ca]">
                本次已生成 {createdBatch.length} 个活动码：
              </strong>
              <button
                type="button"
                className="dm-btn secondary sm"
                onClick={() => void handleCopy(createdBatch.map((i) => i.code).join('\n'))}
              >
                <Copy className="h-3 w-3" />
                复制全部
              </button>
            </div>
            <div className="flex flex-wrap gap-1.5">
              {createdBatch.map((item) => (
                <span key={item.id || item.code} className="pill ok mono">
                  {item.code}
                </span>
              ))}
            </div>
          </div>
        )}
      </section>

      {/* 活动码列表 */}
      <section className="card !mb-0">
        <div className="card-title">
          <span>活动码列表</span>
          <span className="hint">共 {promosTotal} 个活动码</span>
        </div>
        {promosLoading && promos.length === 0 ? (
          <div className="empty">正在加载活动码列表…</div>
        ) : promos.length === 0 ? (
          <div className="empty">暂无活动码，可在上方创建单码或批量码。</div>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>活动码</th>
                  <th>奖励权益</th>
                  <th>使用进度</th>
                  <th>活动 / 备注</th>
                  <th>过期时间</th>
                  <th>状态</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {promos.map((p) => (
                  <tr key={p.id} data-testid={`admin-promo-row-${p.id}`}>
                    <td>
                      <div className="flex items-center gap-1.5">
                        <span className="mono font-bold text-[#f0b849]">{p.code}</span>
                        <button
                          type="button"
                          className="border-0 bg-transparent p-0 text-white/45 hover:text-white cursor-pointer"
                          title="复制活动码"
                          aria-label={`复制活动码 ${p.code}`}
                          onClick={() => void handleCopy(p.code)}
                        >
                          <Copy className="h-3 w-3" />
                        </button>
                        {copiedCode === p.code && (
                          <span className="text-[10px] text-[#30d18d]">已复制</span>
                        )}
                      </div>
                    </td>
                    <td>
                      {p.reward_kind === 'trial_sub' ? (
                        <span className="pill gold">
                          {p.trial_days} 天体验会员 · {p.trial_quota} 次
                        </span>
                      ) : (
                        <span className="pill ok">+{p.credits_amount} 积分</span>
                      )}
                    </td>
                    <td className="num">
                      {p.used_count} / {p.max_uses}
                      <div className="field-help">单人限 {p.per_user_limit} 次</div>
                    </td>
                    <td>
                      <div>{p.campaign || '—'}</div>
                      {p.note && <div className="field-help">{p.note}</div>}
                    </td>
                    <td className="num">{p.expires_at ? fmtISOTime(p.expires_at) : '永久有效'}</td>
                    <td>
                      <span className={`pill ${p.status === 'active' ? 'ok' : 'warn'}`}>
                        {p.status === 'active' ? '生效中' : '已停用'}
                      </span>
                    </td>
                    <td>
                      <button
                        type="button"
                        className="dm-btn secondary sm"
                        disabled={updatingId === p.id}
                        data-testid={`admin-promo-toggle-${p.id}`}
                        onClick={() => void handleToggle(p)}
                      >
                        {updatingId === p.id
                          ? '处理中…'
                          : p.status === 'active'
                            ? '停用'
                            : '启用'}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <PaginationBar
          page={promosPage}
          pageSize={PAGE_SIZE}
          total={promosTotal}
          loading={promosLoading}
          testId="promos"
          onPageChange={onPageChange}
        />
      </section>
    </div>
  );
}
