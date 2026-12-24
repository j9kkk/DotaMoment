import type { Highlights, PreviewKeyEvent, Template } from '../types/api';
import { heroCnByName } from './heroes';

export const STORAGE_STEAM_KEY = 'dotamoment.steam32_id';
export const STORAGE_PENDING_REF_KEY = 'dotamoment.pending_ref';

export const FALLBACK_TEMPLATE: Template = {
  id: 'cinema-combat-16x9',
  name: '电影级战斗混剪 (16:9)',
  description: '电影级高燃战斗混剪：宽银幕黑边 + 变速推镜 + 史诗 BGM 踩点',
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
  cancelled: '已终止',
};

export const STAGE_TEXT: Record<string, string> = {
  queued: '排队等待处理',
  fetching_replay: '拉取回放',
  opening_replay: '打开回放',
  parsing_replay: '解析回放',
  detecting_highlights: '识别高光',
  highlights_ready: '高光已就绪，等待渲染',
  requeued_after_restart: '排队等待渲染节点接单',
  claimed: '渲染节点已接单',
  loading_replay: '加载回放中',
  recording_clip: '实录高光片段',
  recording: '实录高光片段',
  compositing: '混剪合成成片',
  encoding: '硬件编码中',
  uploading: '上传成片与封面',
  rendered: '渲染完成',
  cancelled: '用户已终止',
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

export const LOBBY_TYPE_TEXT: Record<number, string> = {
  0: '普通匹配',
  2: '锦标赛',
  7: '天梯',
  9: '勇士联赛',
};

export function formatMatchMode(gameMode: number, lobbyType?: number | null): string {
  if (gameMode === 23) return '快速模式';
  if (lobbyType === 7) {
    if (gameMode === 22 || gameMode === 1) return '天梯全选';
    if (gameMode === 3) return '天梯随机征召';
    if (gameMode === 2) return '天梯队长模式';
    return '天梯对战';
  }
  if (lobbyType === 9) {
    return gameMode === 2 ? '勇士联赛 · 队长模式' : '勇士联赛';
  }
  if (lobbyType === 2) {
    return gameMode === 2 ? '锦标赛 · 队长模式' : '锦标赛';
  }
  if (lobbyType === 0) {
    if (gameMode === 22 || gameMode === 1) return '普通全选';
    if (gameMode === 3) return '普通随机征召';
    if (gameMode === 2) return '普通队长模式';
  }
  return GAME_MODE_TEXT[gameMode] || '';
}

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
    if (normLabel && CLIP_LABEL_ALIAS_CN[normLabel]) {
      return CLIP_LABEL_ALIAS_CN[normLabel];
    }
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

export const CLIP_TAG_CN: Record<string, string> = {
  first_blood: '一血',
  blink_read: '预判位移',
  fog_blind: '迷雾盲杀',
  long_range: '超远狙杀',
  mid_range: '远距命中',
  clutch_survived: '残血存活',
  clutch_trade: '丝血互换',
  burst_delete: '瞬间爆发',
  underleveled: '越级反杀',
  outnumbered: '以少打多',
  solo_damage: '高额单杀',
  skirmish: '连续收割',
  godlike: '超神',
  teamfight: '团战',
  aegis_snatch: '抢盾',
  buyback_turnaround: '买活反杀',
  roshan_wipe: '肉山团灭',
};

const NOISY_INTERNAL_TAGS = new Set([
  'skillshot',
  'multikill',
  'streak',
  'teamfight_setup',
  'solo_kill',
]);

export function clipTagCN(tag: string, labelCn?: string): string | null {
  const key = normalizeClipKey(tag);
  if (!key || NOISY_INTERNAL_TAGS.has(key)) return null;
  const cn = CLIP_TAG_CN[key];
  if (!cn) return null;
  if (labelCn && cn === labelCn.trim()) return null;
  return cn;
}

const KEY_EVENT_VERB_CN: Record<string, string> = {
  kill: '击杀',
  assist: '助攻',
  low_hp: '残血',
  ultimate: '团控',
  cast: '释放',
  save: '救人',
  buyback: '买活',
  aegis_snatch: '抢盾',
  godlike: '超神',
  burst_start: '爆发起手',
};

export function formatKeyEventCN(ev: PreviewKeyEvent): string {
  const backendDesc = typeof ev.desc === 'string' ? ev.desc.trim() : '';
  if (backendDesc) return backendDesc;

  const normType = normalizeClipKey(ev.type);
  const verb = KEY_EVENT_VERB_CN[normType] || '关键操作';
  const targetCn = ev.target ? heroCnByName(ev.target) : '';
  if (targetCn) {
    return `${verb}${targetCn}`;
  }
  return verb;
}

export function cameraReasonCN(reason?: string): string {
  const raw = String(reason || '').trim();
  if (!raw) return '精彩操作自动切换第一视角';
  if (/[\u4e00-\u9fa5]/.test(raw)) return raw;
  const lower = raw.toLowerCase();
  if (
    lower.includes('skillshot') ||
    lower.includes('long_range') ||
    lower.includes('blink_read') ||
    lower.includes('fog_blind')
  ) {
    return '超远/预判狙杀自动切换第一视角';
  }
  if (lower.includes('clutch') || lower.includes('low_hp')) {
    return '残血极限反杀自动切换第一视角';
  }
  if (lower.includes('solo_outplay') || lower.includes('burst')) {
    return '高光单杀/爆发自动切换第一视角';
  }
  return '精彩操作自动切换第一视角';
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

export function fmtRelativeTime(unixSec: number): string {
  const ts = Number(unixSec);
  if (!Number.isFinite(ts) || ts <= 0) return '时间未知';
  const diff = Math.max(0, Math.floor(Date.now() / 1000) - ts);
  if (diff < 60) return '刚刚';
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`;
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`;
  if (diff < 86400 * 30) return `${Math.floor(diff / 86400)} 天前`;
  const d = new Date(ts * 1000);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

export function fmtExactTime(unixSec: number): string {
  const ts = Number(unixSec);
  if (!Number.isFinite(ts) || ts <= 0) return '';
  return new Date(ts * 1000).toLocaleString('zh-CN', { hour12: false });
}

export function fmtISOTime(iso?: string | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString('zh-CN', { hour12: false });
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

export function isSafeURL(url?: string): boolean {
  if (typeof url !== 'string' || !url) return false;
  return (
    (url.startsWith('/') && !url.startsWith('//')) ||
    url.startsWith('http://') ||
    url.startsWith('https://')
  );
}

export function makeShareURL(jobID: string, shareToken?: string): string {
  const base = `${window.location.origin}/share/${encodeURIComponent(jobID)}`;
  if (shareToken) {
    return `${base}?t=${encodeURIComponent(shareToken)}`;
  }
  return base;
}

export function makeSharePath(jobID: string, shareToken?: string): string {
  const base = `/share/${encodeURIComponent(jobID)}`;
  if (shareToken) {
    return `${base}?t=${encodeURIComponent(shareToken)}`;
  }
  return base;
}

export function appendShareTokenToMediaURL(url: string, shareToken?: string): string {
  if (!url || !shareToken) return url;
  // 仅对控制面相对路径追加 ?t=，不污染外链 CDN URL
  if (!url.startsWith('/api/jobs/')) return url;
  if (url.includes('share_token=') || url.includes('t=')) return url;
  const sep = url.includes('?') ? '&' : '?';
  return `${url}${sep}t=${encodeURIComponent(shareToken)}`;
}

export function parseTimeSec(raw: string): number | null {
  const s = String(raw || '').trim();
  if (!s) return null;
  if (/^\d+(\.\d+)?$/.test(s)) return Number(s);
  const parts = s.split(':').map((x) => x.trim());
  if (parts.length !== 2 && parts.length !== 3) return Number.NaN;
  const nums = parts.map((p) => (/^\d+$/.test(p) ? Number(p) : Number.NaN));
  if (nums.some((n) => !Number.isFinite(n))) return Number.NaN;
  if (parts.length === 2) {
    if (nums[1] >= 60) return Number.NaN;
    return nums[0] * 60 + nums[1];
  }
  if (nums[1] >= 60 || nums[2] >= 60) return Number.NaN;
  return nums[0] * 3600 + nums[1] * 60 + nums[2];
}

export async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // fallback to execCommand
    }
  }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.style.position = 'fixed';
  ta.style.left = '-9999px';
  document.body.appendChild(ta);
  ta.select();
  let ok = false;
  try {
    ok = document.execCommand('copy');
  } catch {
    ok = false;
  }
  ta.remove();
  return ok;
}

export function safeLocalStorageGet(key: string): string {
  try {
    return window.localStorage.getItem(key) || '';
  } catch {
    return '';
  }
}

export function safeLocalStorageSet(key: string, value: string): void {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // ignore storage quota errors
  }
}

export function safeLocalStorageRemove(key: string): void {
  try {
    window.localStorage.removeItem(key);
  } catch {
    // ignore
  }
}
