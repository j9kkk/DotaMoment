import type {
  Highlights,
  Job,
  LedgerEntry,
  PublishKitResponse,
  PublishPlatformKey,
  RecentMatch,
  Template,
} from '../types/api';

const STEAM64_OFFSET = 76561197960265728n;
const MAX_STEAM32 = 4294967295;

export const FALLBACK_TEMPLATE: Template = {
  id: 'cinema-combat-16x9',
  name: '电影级战斗混剪 (16:9)',
  description: '16:9 电影级高燃战斗混剪',
  aspect: '16:9',
  width: 1920,
  height: 1080,
  fps: 60,
  is_default: true,
};

export const STATUS_TEXT: Record<string, string> = {
  analyzing: '分析中',
  ready_to_render: '等待渲染',
  rendering: '渲染中',
  done: '已完成',
  failed: '失败',
  cancelled: '已取消',
};

export const STAGE_TEXT: Record<string, string> = {
  queued: '排队等待解析',
  analyze_queued: '排队等待解析',
  syncing_replay_meta: '同步官方回放地址',
  fetching_replay: '拉取官方回放',
  downloading_replay: '下载官方回放',
  decompressing_replay: '解压校验回放',
  opening_replay: '打开回放文件',
  parsing_replay: '解析战斗日志',
  detecting_highlights: '智能识别高光',
  highlights_ready: '高光已就绪，等待渲染',
  requeued_after_restart: '重启后重新排队',
  requeued_lease_timeout: '渲染超时重试中',
  claimed: '渲染节点已接单',
  loading_replay: '加载回放中',
  recording_clip: '实录高光片段',
  recording: '实录高光片段',
  compositing: '混剪合成成片',
  encoding: '硬件编码中',
  uploading: '上传成片与封面',
  storing: '正在归档成片',
  rendered: '渲染完成',
};

export function formatEta(sec?: number | null): string {
  const s = Number(sec);
  if (!Number.isFinite(s) || s <= 0) return '';
  if (s < 55) return '约 1 分钟内';
  const mins = Math.max(1, Math.ceil(s / 60));
  if (mins === 1) return '约 1 分钟';
  return `约 ${mins} 分钟`;
}

export function formatElapsedClock(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  const m = Math.floor(s / 60);
  const r = s % 60;
  return `${String(m).padStart(2, '0')}:${String(r).padStart(2, '0')}`;
}

export function activePipelineStep(status?: string, stage?: string): 1 | 2 | 3 | 4 {
  if (status === 'analyzing') return 1;
  if (status === 'ready_to_render') return 2;
  if (status === 'rendering') {
    if (stage === 'compositing' || stage === 'encoding' || stage === 'uploading' || stage === 'storing') {
      return 4;
    }
    return 3;
  }
  return 4;
}

export function stageHelperHint(stage?: string, status?: string, stageDetail?: string): string {
  const detail = String(stageDetail || '').trim();
  if (detail) return detail;
  if (status === 'analyzing') {
    switch (stage) {
      case 'queued':
      case 'analyze_queued':
        return '正在等待分析通道，完成后自动拉取并解析本局高光';
      case 'syncing_replay_meta':
        return '新对局/国服局需向 OpenDota 请求同步回放地址，通常需 5–20 秒';
      case 'fetching_replay':
      case 'downloading_replay':
        return '首次拉取 Valve 官方录像（约 50–150MB）约需 20–60 秒，可开启微信提醒放心离开';
      case 'decompressing_replay':
        return '录像已下载完毕，正在本地高速解压与校验';
      case 'opening_replay':
      case 'parsing_replay':
        return '正在逐帧分析整场击杀与团战轨迹（约 5–15 秒）';
      case 'detecting_highlights':
        return '正在筛选精彩操作并生成时间轴';
      default:
        return '后台正在准备本局回放与高光数据，完成后自动入队';
    }
  }
  if (status === 'ready_to_render') {
    return '高光片段已识别就绪，渲染节点空闲后将自动接单制作';
  }
  if (status === 'rendering') {
    if (stage === 'compositing' || stage === 'encoding') return '正在混剪包装与高清编码';
    if (stage === 'uploading' || stage === 'storing') return '成片已生成，正在上传封面与高清视频';
    return '正在启动回放录制精彩镜头，完成后自动合成成片';
  }
  return '';
}

export function friendlyPreviewError(raw: string): string {
  const msg = String(raw || '').trim();
  if (!msg) return '高光预览解析失败，请稍后重试';
  if (msg.includes('429') || msg.includes('限流')) {
    return 'OpenDota 上游接口暂时限流，请约 1 分钟后重试';
  }
  if (msg.includes('超时') || msg.toLowerCase().includes('timeout')) {
    return '本局回放拉取等待较长已超时，后台可能仍在缓存，稍后重试通常会秒开';
  }
  if (msg.includes('404') || msg.includes('过期') || msg.includes('cluster/replay_salt')) {
    return '暂未获取到该局官方回放（可能刚结束尚未同步，或已超 14 天保留期）';
  }
  return msg;
}

export const BGM_TEXT: Record<string, string> = {
  '': '跟随模板',
  none: '纯游戏原声',
  epic: '史诗电竞',
  edm: '电音高燃',
  hype: '节奏卡点',
};

export const QUALITY_TEXT: Record<string, string> = {
  social: '社交版',
  high: '1080p60 原画',
};

export const GAME_MODE_TEXT: Record<number, string> = {
  1: '全阵营选择',
  2: '队长模式',
  3: '随机征召',
  4: '单一征召',
  5: '全随机',
  18: '技能征召',
  22: '天梯/全选',
  23: '快速模式',
};

export const BILLING_STATE_TEXT: Record<string, string> = {
  none: '免费',
  guest_quota: '访客体验',
  sub_quota: '月卡免扣',
  frozen: '已冻结积分',
  settled: '已结算',
  refunded: '已自动退还',
};

export const LEDGER_KIND_TEXT: Record<string, string> = {
  signup_bonus: '注册赠礼',
  freeze: '任务冻结',
  settle: '成片核销',
  refund: '失败退还',
  topup: '积分充值',
  sub_grant: '会员赠积分',
  referral_reward: '邀请返点',
  referral_milestone: '邀请里程碑奖励',
  promo_redeem: '福利码兑换',
  admin_adjust: '人工调账',
  admin_refund: '退款扣回',
};

export interface FormattedLedgerDisplay {
  title: string;
  deltaText: string;
  tone: 'ok' | 'bad' | 'warn' | 'muted';
  balanceSummary: string;
}

/**
 * Convert double-entry credit ledger rows (delta_balance + delta_frozen) into
 * natural, user-facing Chinese semantics (never displaying green "+0" for freeze/settle).
 */
export function formatLedgerEntry(
  entry: Pick<LedgerEntry, 'kind' | 'delta_balance' | 'delta_frozen' | 'balance_after' | 'frozen_after'>,
): FormattedLedgerDisplay {
  const kind = String(entry.kind || '').trim();
  const deltaBal = Number(entry.delta_balance || 0);
  const deltaFrz = Number(entry.delta_frozen || 0);
  const balAfter = Number(entry.balance_after || 0);

  if (kind === 'freeze' || (deltaBal < 0 && deltaFrz > 0)) {
    const amt = Math.abs(deltaBal || deltaFrz);
    return {
      title: '预扣冻结',
      deltaText: `冻结 ${amt}`,
      tone: 'warn',
      balanceSummary: `可用余额 ${balAfter} · 冻结中 ${Number(entry.frozen_after || 0)}`,
    };
  }

  if (kind === 'settle' || (deltaBal === 0 && deltaFrz < 0)) {
    const amt = Math.abs(deltaFrz);
    return {
      title: '渲染结算',
      deltaText: amt > 0 ? `核销 ${amt}` : '已结算',
      tone: 'muted',
      balanceSummary: `从冻结扣减 · 可用余额 ${balAfter}`,
    };
  }

  if (kind === 'refund' || (deltaBal > 0 && deltaFrz < 0)) {
    const amt = Math.abs(deltaBal || deltaFrz);
    return {
      title: '任务退还',
      deltaText: `+${amt}`,
      tone: 'ok',
      balanceSummary: `退回可用余额 · 余额 ${balAfter}`,
    };
  }

  if (kind === 'admin_refund') {
    const text = deltaBal > 0 ? `+${deltaBal}` : `${deltaBal}`;
    return {
      title: '退款扣回',
      deltaText: text,
      tone: deltaBal < 0 ? 'bad' : 'muted',
      balanceSummary: `可用余额 ${balAfter}`,
    };
  }

  const title = LEDGER_KIND_TEXT[kind] || kind || '积分变动';
  if (deltaBal > 0) {
    return {
      title,
      deltaText: `+${deltaBal}`,
      tone: 'ok',
      balanceSummary: `可用余额 ${balAfter}`,
    };
  }
  if (deltaBal < 0) {
    return {
      title,
      deltaText: `${deltaBal}`,
      tone: 'bad',
      balanceSummary: `可用余额 ${balAfter}`,
    };
  }
  return {
    title,
    deltaText: '0',
    tone: 'muted',
    balanceSummary: `可用余额 ${balAfter}`,
  };
}

export const ORDER_STATUS_TEXT: Record<string, string> = {
  pending: '待支付',
  paid: '已支付',
  closed: '已关闭',
  refunded: '已退款',
};

export const PLAN_NAME_TEXT: Record<string, string> = {
  creator_monthly: '创作者月卡',
  creator_quarterly: '创作者季卡',
  creator_trial: '创作者体验卡',
};

export const TEMPLATE_NAME_TEXT: Record<string, string> = {
  'esports-clean-16x9': '电竞简洁风 (16:9)',
  'cinema-combat-16x9': '电影级战斗混剪 (16:9)',
  'pro-cast-16x9': '赛事纯享解说 (16:9)',
  'bilibili-epic-16x9': 'B站史诗横屏 (16:9)',
  'douyin-headline-9x16': '抖音标题风 (9:16)',
  'vertical-hype-9x16': '竖屏高燃风 (9:16)',
  'combat-rush-9x16': '极速高能战斗剪辑 (9:16)',
  'phonk-montage-9x16': 'Phonk 暗黑踩点 (9:16)',
};

export function templateNameText(templateId?: string): string {
  const clean = String(templateId || '').trim();
  if (!clean) return '';
  if (TEMPLATE_NAME_TEXT[clean]) return TEMPLATE_NAME_TEXT[clean];
  if (clean.includes('9x16')) return `${clean} (9:16)`;
  if (clean.includes('16x9')) return `${clean} (16:9)`;
  return clean;
}

export const CLIP_TYPE_LABEL_CN: Record<string, string> = {
  rampage: '五杀暴走',
  ultra_kill: '四杀狂飙',
  roshan_wipe: '肉山团灭',
  buyback_turnaround: '买活反杀',
  aegis_snatch: '极限抢盾',
  clutch_kill: '残血反杀',
  skillshot_kill: '预判狙杀',
  big_ultimate: '完美团控',
  clutch_save: '极限救人',
  clutch_interrupt: '极限断大',
  tp_countergank: '千里支援',
  solo_outplay: '以少打多',
  burst_delete: '瞬间秒杀',
  skirmish: '连续收割',
  triple_kill: '三杀收割',
  double_kill: '双杀斩获',
  godlike: '超越神杀',
  teamfight: '高能团战',
  solo_kill: '精准单杀',
  custom: '自定义高光',
};

const CLIP_LABEL_ALIAS_CN: Record<string, string> = {
  ...CLIP_TYPE_LABEL_CN,
  hero_kill: '精准单杀',
  custom_clip: '自定义高光',
  highlight: '天秀高光',
};

function normalizeClipKey(raw?: string): string {
  return String(raw || '')
    .trim()
    .toLowerCase()
    .replace(/[\s-]+/g, '_');
}

export function clipLabelCN(type?: string, label?: string, labelCn?: string): string {
  const trimmedCn = String(labelCn || '').trim();
  if (trimmedCn) {
    return trimmedCn;
  }
  const normType = normalizeClipKey(type);
  const trimmedLabel = String(label || '').trim();
  const normLabel = normalizeClipKey(trimmedLabel);

  if (normType === 'custom' && trimmedLabel && normLabel !== 'custom' && normLabel !== 'custom_clip') {
    return trimmedLabel;
  }
  if (normType && CLIP_LABEL_ALIAS_CN[normType]) {
    return CLIP_LABEL_ALIAS_CN[normType];
  }
  if (normLabel && CLIP_LABEL_ALIAS_CN[normLabel]) {
    return CLIP_LABEL_ALIAS_CN[normLabel];
  }
  return trimmedLabel || String(type || '').trim() || '高光时刻';
}

export function formatPublishKitCopy(
  kit: PublishKitResponse | null | undefined,
  platform: PublishPlatformKey,
): string {
  if (!kit || !kit.platforms) return '';
  const copy = kit.platforms[platform];
  if (!copy) return '';
  if (copy.full_text && copy.full_text.trim()) {
    return copy.full_text.trim();
  }
  const tags = Array.isArray(copy.hashtags) ? copy.hashtags.filter(Boolean).join(' ') : '';
  return [copy.title?.trim(), copy.description?.trim(), tags].filter(Boolean).join('\n\n');
}

export const ACTIVE_JOB_STATUSES = new Set(['analyzing', 'ready_to_render', 'rendering']);
export const TERMINAL_JOB_STATUSES = new Set(['done', 'failed', 'cancelled']);

export function statusText(st?: string): string {
  if (!st) return '';
  return STATUS_TEXT[st] || STAGE_TEXT[st] || st;
}

export function stageText(st?: string): string {
  if (!st) return '';
  return STAGE_TEXT[st] || STATUS_TEXT[st] || st;
}

export function billingStateText(st?: string): string {
  if (!st) return '';
  return BILLING_STATE_TEXT[st] || st;
}

export function ledgerKindText(kind?: string): string {
  if (!kind) return '';
  return LEDGER_KIND_TEXT[kind] || kind;
}

export function orderStatusText(st?: string): string {
  if (!st) return '';
  return ORDER_STATUS_TEXT[st] || st;
}

export function planNameText(code?: string): string {
  if (!code) return '';
  return PLAN_NAME_TEXT[code] || code;
}

export function gameModeText(mode?: number, lobbyType?: number | null): string {
  if (mode === undefined || mode === null) return '常规对局';
  if (mode === 23) return '快速模式';
  if (lobbyType === 7) {
    if (mode === 22 || mode === 1) return '天梯全选';
    if (mode === 3) return '天梯随机征召';
    if (mode === 2) return '天梯队长模式';
    return '天梯对战';
  }
  if (lobbyType === 9) {
    return mode === 2 ? '勇士联赛 · 队长模式' : '勇士联赛';
  }
  if (lobbyType === 2) {
    return mode === 2 ? '锦标赛 · 队长模式' : '锦标赛';
  }
  if (lobbyType === 0) {
    if (mode === 22 || mode === 1) return '普通全选';
    if (mode === 3) return '普通随机征召';
    if (mode === 2) return '普通队长模式';
  }
  return GAME_MODE_TEXT[mode] || `模式 #${mode}`;
}

export function templateOptionLabel(t: Template): string {
  const name = String(t.name || t.id || '');
  const aspect = String(t.aspect || '');
  if (!aspect || name.includes(aspect)) return name;
  return `${name} · ${aspect}`;
}

export function fmtSec(v: number | undefined | null): string {
  const s = Math.max(0, Math.round(Number(v) || 0));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const r = s % 60;
  if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${String(r).padStart(2, '0')}`;
  return `${m}:${String(r).padStart(2, '0')}`;
}

export function fmtRelativeTime(unixSec: number, nowMs = Date.now()): string {
  const ts = Number(unixSec);
  if (!Number.isFinite(ts) || ts <= 0) return '时间未知';
  const diff = Math.max(0, Math.floor(nowMs / 1000) - ts);
  if (diff < 60) return '刚刚';
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`;
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`;
  if (diff < 86400 * 30) return `${Math.floor(diff / 86400)} 天前`;
  const d = new Date(ts * 1000);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

export function fmtISOTime(iso?: string | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function fmtDateTimeValue(val?: string | number | null): string {
  if (val === undefined || val === null || val === '') return '—';
  if (typeof val === 'number') {
    if (!Number.isFinite(val) || val <= 0) return '—';
    const ms = val > 1e12 ? val : val * 1000;
    return fmtISOTime(new Date(ms).toISOString());
  }
  return fmtISOTime(val);
}

export function fmtYuan(fen: number): string {
  const val = (Number(fen) || 0) / 100;
  return `¥${val.toFixed(2)}`;
}

export function heroShort(name?: string): string {
  return String(name || '').replace(/^npc_dota_hero_/, '').replace(/_/g, ' ');
}

export function heroDisplay(h?: Highlights | null): string {
  if (!h) return '';
  if (h.hero_cn && h.hero_cn.trim()) return h.hero_cn.trim();
  return heroShort(h.hero_name);
}

export function hasKDA(h?: Highlights | null): boolean {
  return Boolean(
    h &&
      (typeof h.kills === 'number' ||
        typeof h.deaths === 'number' ||
        typeof h.assists === 'number'),
  );
}

export function formatKDA(h?: Highlights | null): string {
  if (!hasKDA(h)) return '';
  return `${h?.kills || 0}/${h?.deaths || 0}/${h?.assists || 0}`;
}

export function formatMatchKDA(m: Pick<RecentMatch, 'kills' | 'deaths' | 'assists'>): string {
  return `${m.kills || 0}/${m.deaths || 0}/${m.assists || 0}`;
}

export interface MatchBadge {
  key: 'win' | 'loss' | 'high_kill' | 'valid_replay' | 'expired';
  label: string;
  tone: 'ok' | 'bad' | 'gold' | 'accent' | 'muted';
}

export function isHighKillMatch(match: Pick<RecentMatch, 'kills'>): boolean {
  return Number(match.kills || 0) >= 10;
}

export function isMatchHighlightWorthy(
  match: Pick<RecentMatch, 'kills' | 'win' | 'replay_expired'>,
): boolean {
  if (match.replay_expired) return false;
  return Boolean(match.win && isHighKillMatch(match));
}

export function getMatchHighlightBadges(match: RecentMatch): MatchBadge[] {
  const badges: MatchBadge[] = [
    match.win
      ? { key: 'win', label: '胜局', tone: 'ok' }
      : { key: 'loss', label: '败局', tone: 'bad' },
  ];

  if (isHighKillMatch(match)) {
    badges.push({ key: 'high_kill', label: '高杀推荐', tone: 'gold' });
  }

  if (match.replay_expired) {
    badges.push({ key: 'expired', label: '回放已过期', tone: 'muted' });
  } else {
    badges.push({ key: 'valid_replay', label: '回放有效', tone: 'accent' });
  }

  return badges;
}

export function parseSteam32(raw: string): number | null {
  const trimmed = String(raw || '').trim();
  if (!/^\d+$/.test(trimmed)) return null;
  try {
    const big = BigInt(trimmed);
    if (big <= 0n) return null;
    if (big > BigInt(MAX_STEAM32)) {
      if (big > STEAM64_OFFSET) {
        const converted = big - STEAM64_OFFSET;
        if (converted > 0n && converted <= BigInt(MAX_STEAM32)) {
          return Number(converted);
        }
      }
      return null;
    }
    return Number(big);
  } catch {
    return null;
  }
}

export interface ParsedSceneParams {
  id: string;
  t: string;
  ref: string;
  raw: Record<string, string>;
}

/**
 * Parse WeChat Mini Program QR code `query.scene` parameter.
 * Supports URL-encoded or plain `id=...&t=...&ref=...` and compact forms such as `r=CODE` / `j=JOB_ID`.
 */
export function parseSceneParams(scene?: string | null): ParsedSceneParams {
  const result: ParsedSceneParams = { id: '', t: '', ref: '', raw: {} };
  if (!scene) return result;
  let decoded = String(scene).trim();
  if (!decoded) return result;

  for (let i = 0; i < 2; i += 1) {
    if (!/%[0-9A-Fa-f]{2}/.test(decoded)) break;
    try {
      const next = decodeURIComponent(decoded);
      if (next === decoded) break;
      decoded = next;
    } catch {
      break;
    }
  }

  for (const part of decoded.split('&')) {
    const trimmed = part.trim();
    if (!trimmed) continue;
    const eqIdx = trimmed.indexOf('=');
    if (eqIdx <= 0) continue;
    const key = trimmed.slice(0, eqIdx).trim();
    const val = trimmed.slice(eqIdx + 1).trim();
    if (!key || !val) continue;
    result.raw[key] = val;
  }

  result.id = (result.raw.id || result.raw.j || '').trim();
  result.t = (result.raw.t || result.raw.share_token || '').trim();
  result.ref = (result.raw.ref || result.raw.r || '').trim().toUpperCase();
  return result;
}

export function buildSharePagePath(jobId: string, shareToken?: string, refCode?: string): string {
  const params: string[] = [`id=${encodeURIComponent(jobId)}`];
  if (shareToken && shareToken.trim()) {
    params.push(`t=${encodeURIComponent(shareToken.trim())}`);
  }
  if (refCode && refCode.trim()) {
    params.push(`ref=${encodeURIComponent(refCode.trim().toUpperCase())}`);
  }
  return `/pages/share/index?${params.join('&')}`;
}

export function buildShareTimelineQuery(jobId: string, shareToken?: string, refCode?: string): string {
  const params: string[] = [];
  if (jobId && jobId.trim()) {
    params.push(`id=${encodeURIComponent(jobId.trim())}`);
  }
  if (shareToken && shareToken.trim()) {
    params.push(`t=${encodeURIComponent(shareToken.trim())}`);
  }
  if (refCode && refCode.trim()) {
    params.push(`ref=${encodeURIComponent(refCode.trim().toUpperCase())}`);
  }
  return params.join('&');
}

export function buildSubscribePagePath(jobId: string, shareToken?: string): string {
  const params: string[] = [`id=${encodeURIComponent(jobId)}`];
  if (shareToken && shareToken.trim()) {
    params.push(`t=${encodeURIComponent(shareToken.trim())}`);
  }
  return `pages/share/index?${params.join('&')}`;
}

export function buildShareCardTitle(job: Job | null | undefined): string {
  if (!job) return 'DotaMoment · Dota 2 自动高光集锦';
  const hero = heroDisplay(job.highlights);
  const kda = formatKDA(job.highlights);
  const badge =
    job.highlights && typeof job.highlights.kills === 'number' && job.highlights.kills >= 10
      ? '【高杀高光】'
      : '【高光时刻】';
  if (hero && kda) {
    return `${badge}${hero} ${kda} · Dota 2 高光集锦`;
  }
  if (hero) {
    return `${badge}${hero} · Dota 2 高光集锦`;
  }
  return `${badge}对局 #${job.match_id} · Dota 2 高光集锦`;
}
