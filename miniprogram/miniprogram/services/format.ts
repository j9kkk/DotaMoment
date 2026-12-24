import type {
  Highlights,
  Job,
  PublishKitResponse,
  PublishPlatformKey,
  RecentMatch,
  Template,
} from '../types/api';

const STEAM64_OFFSET = 76561197960265728n;
const MAX_STEAM32 = 4294967295;

export const FALLBACK_TEMPLATE: Template = {
  id: 'esports-clean-16x9',
  name: '电竞简洁风 (16:9)',
  description: '16:9 横屏电竞简洁风',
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
};

export const STAGE_TEXT: Record<string, string> = {
  queued: '排队中',
  fetching_replay: '拉取回放',
  opening_replay: '打开回放',
  parsing_replay: '解析回放',
  detecting_highlights: '识别高光',
  highlights_ready: '高光已就绪',
  requeued_after_restart: '重启后重新排队',
  claimed: '渲染节点已领取',
  rendered: '渲染完成',
};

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
  admin_adjust: '人工调账',
};

export const ORDER_STATUS_TEXT: Record<string, string> = {
  pending: '待支付',
  paid: '已支付',
  closed: '已关闭',
  refunded: '已退款',
};

export const PLAN_NAME_TEXT: Record<string, string> = {
  creator_monthly: '创作者月卡',
  creator_quarterly: '创作者季卡',
};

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

export function clipLabelCN(type?: string, label?: string): string {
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
