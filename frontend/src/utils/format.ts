import type { Highlights, LedgerEntry, PreviewKeyEvent, Template } from '../types/api';
import { heroCnByName } from './heroes';

export const STORAGE_STEAM_KEY = 'dotamoment.steam32_id';
export const STORAGE_PENDING_REF_KEY = 'dotamoment.pending_ref';

export const FALLBACK_TEMPLATE: Template = {
  id: 'cinema-combat-16x9',
  name: '电影级战斗混剪 (16:9)',
  description: '16:9 电影级高燃战斗混剪：非线性变速、节奏踩点与宽银幕视觉',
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
  requeued_after_restart: '排队等待渲染节点接单',
  requeued_lease_timeout: '渲染节点超时，已重新排队',
  claimed: '渲染节点已接单',
  loading_replay: '加载回放中',
  recording_clip: '实录高光片段',
  recording: '实录高光片段',
  compositing: '混剪合成成片',
  encoding: '硬件编码中',
  uploading: '上传成片与封面',
  storing: '正在归档存储成片',
  rendered: '渲染完成',
  cancelled: '用户已终止',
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
        return '正在等待分析通道，完成后将自动拉取并解析本局高光';
      case 'syncing_replay_meta':
        return '新对局/国服局需向 OpenDota 请求同步回放地址，通常需 5–20 秒';
      case 'fetching_replay':
      case 'downloading_replay':
        return '首次拉取 Valve 官方录像（约 50–150MB）视海外节点速度需 20–60 秒，可放心离开本页';
      case 'decompressing_replay':
        return '录像已下载完毕，正在本地高速解压与校验';
      case 'opening_replay':
      case 'parsing_replay':
        return '正在逐帧扫描整场击杀、团战与技能释放轨迹（约 5–15 秒）';
      case 'detecting_highlights':
        return '正在为精彩操作打分、定位视角并生成时间轴';
      default:
        return '后台正在准备本局回放与高光数据，完成后自动进入渲染队列';
    }
  }
  if (status === 'ready_to_render') {
    return '高光片段已识别就绪，渲染节点空闲后将自动接单制作';
  }
  if (status === 'rendering') {
    switch (stage) {
      case 'compositing':
      case 'encoding':
        return '正在进行特效包装、转场混剪与高清编码';
      case 'uploading':
      case 'storing':
        return '成片已生成，正在上传封面与高清视频';
      default:
        return '正在启动回放录制精彩镜头，完成后自动合成成片';
    }
  }
  return '';
}

export function friendlyPreviewError(raw: string): string {
  const msg = String(raw || '').trim();
  if (!msg) return '预览解析失败，请稍后重试。';
  if (msg.includes('429') || msg.includes('限流')) {
    return 'OpenDota 上游接口暂时限流，请约 1 分钟后重试，或直接手动填写高光时间。';
  }
  if (msg.includes('超时') || msg.toLowerCase().includes('timeout')) {
    return '本局回放拉取或解析等待较长已触发超时，系统可能仍在后台缓存，稍后重试通常会秒开，或直接点击一键生成。';
  }
  if (msg.includes('404') || msg.includes('过期') || msg.includes('cluster/replay_salt')) {
    return '暂未获取到该局官方回放文件（可能刚结束尚未同步，或已超过 Valve 14 天保留期）。';
  }
  return msg;
}

export function friendlyJobError(raw?: string | null): string {
  const msg = String(raw || '').trim();
  if (!msg) return '渲染失败，请重试本任务';
  const low = msg.toLowerCase();
  if (
    low.includes('brokenpipeerror') ||
    low.includes('broken pipe') ||
    low.includes('errno 32') ||
    low.includes('connectionreseterror') ||
    low.includes('connection aborted')
  ) {
    return '渲染控制通道连接中断，请点击重试重新生成。';
  }
  if (low.includes('vconsole') && (low.includes('not reachable') || low.includes('error') || low.includes('disconnect'))) {
    return '回放控制通道连接异常，请点击重试重新生成。';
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
  freeze: '预扣冻结',
  settle: '渲染结算',
  refund: '任务取消或失败退还',
  topup: '充值到账',
  sub_grant: '会员赠积分',
  referral_reward: '邀请返点',
  referral_milestone: '邀请里程碑奖励',
  promo_redeem: '福利码兑换',
  admin_refund: '退款扣回',
  order_refund: '退款扣回',
  admin_adjust: '人工调账',
};

export interface FriendlyLedgerDisplay {
  label: string;
  amountText: string;
  tone: 'positive' | 'negative' | 'neutral';
  detail: string;
  balanceText: string;
}

export function formatLedgerEntry(entry: LedgerEntry): FriendlyLedgerDisplay {
  const kind = String(entry.kind || '').trim().toLowerCase();
  const label = LEDGER_KIND_TEXT[kind] || entry.kind || '积分变动';
  const defaultDetail = entry.note?.trim() || (entry.ref_id ? `关联单号 ${entry.ref_id}` : '—');
  const balanceText =
    entry.frozen_after > 0
      ? `${entry.balance_after}（冻结 ${entry.frozen_after}）`
      : String(entry.balance_after);

  if (kind === 'freeze') {
    const amt = Math.abs(entry.delta_balance || entry.delta_frozen || 0);
    return {
      label: '预扣冻结',
      amountText: `-${amt} 积分（冻结中）`,
      tone: 'neutral',
      detail: entry.note?.trim() || (entry.ref_id ? `任务 ${entry.ref_id} 预扣冻结` : '任务下单预扣'),
      balanceText,
    };
  }

  if (kind === 'settle') {
    const amt = Math.abs(entry.delta_frozen || entry.delta_balance || 0);
    return {
      label: '渲染结算',
      amountText: `-${amt} 积分`,
      tone: 'negative',
      detail: entry.note?.trim() || (entry.ref_id ? `任务 ${entry.ref_id} 成片结算` : '成片完成核销'),
      balanceText,
    };
  }

  if (kind === 'refund') {
    const amt = Math.abs(entry.delta_balance || entry.delta_frozen || 0);
    return {
      label: '任务取消或失败退还',
      amountText: `+${amt} 积分`,
      tone: 'positive',
      detail: entry.note?.trim() || (entry.ref_id ? `任务 ${entry.ref_id} 退还冻结积分` : '任务退还'),
      balanceText,
    };
  }

  if (kind === 'topup') {
    const amt = Math.abs(entry.delta_balance || 0);
    return {
      label: '充值到账',
      amountText: `+${amt} 积分`,
      tone: 'positive',
      detail: defaultDetail,
      balanceText,
    };
  }

  if (kind === 'admin_refund' || kind === 'order_refund') {
    const amt = Math.abs(entry.delta_balance || 0);
    return {
      label: '退款扣回',
      amountText: `-${amt} 积分`,
      tone: 'negative',
      detail: defaultDetail,
      balanceText,
    };
  }

  const delta = Number(entry.delta_balance) || 0;
  if (delta > 0) {
    return {
      label,
      amountText: `+${delta} 积分`,
      tone: 'positive',
      detail: defaultDetail,
      balanceText,
    };
  }
  if (delta < 0) {
    return {
      label,
      amountText: `${delta} 积分`,
      tone: 'negative',
      detail: defaultDetail,
      balanceText,
    };
  }
  const frozenDelta = Number(entry.delta_frozen) || 0;
  return {
    label,
    amountText: frozenDelta !== 0 ? `${frozenDelta > 0 ? '+' : ''}${frozenDelta} 积分` : '0 积分',
    tone: frozenDelta > 0 ? 'positive' : frozenDelta < 0 ? 'negative' : 'neutral',
    detail: defaultDetail,
    balanceText,
  };
}

export function buildBillingHref(params?: { from?: string; need?: number | null }): string {
  const sp = new URLSearchParams();
  const cleanFrom = String(params?.from || '').trim();
  if (cleanFrom) {
    sp.set('from', cleanFrom);
  }
  const needNum = Number(params?.need);
  if (Number.isFinite(needNum) && needNum > 0) {
    sp.set('need', String(Math.ceil(needNum)));
  }
  const qs = sp.toString();
  return qs ? `/billing?${qs}` : '/billing';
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
  clutch_interrupt: '极限断大',
  tp_countergank: '千里支援',
  spell_reflect: '法术反制',
  highground_fight: '高地攻防',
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
  interrupt: '打断',
  tp: 'TP支援',
  teleport: 'TP支援',
  spell_reflect: '法术反制',
  spell_absorb: '法术反制',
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

export function cameraReasonCN(reason?: string, mode?: string): string {
  const raw = String(reason || '').trim();
  const normMode = String(mode || '').trim().toLowerCase();
  const isPlayerView = !normMode || normMode === 'player_view';
  const viewSuffix = isPlayerView ? '自动切换第一视角' : '英雄追踪视角';
  if (!raw) return isPlayerView ? '精彩操作自动切换第一视角' : '默认英雄追踪视角';
  if (/[\u4e00-\u9fa5]/.test(raw)) return raw;
  const lower = raw.toLowerCase();
  if (
    lower.includes('skillshot') ||
    lower.includes('long_range') ||
    lower.includes('blink_read') ||
    lower.includes('fog_blind')
  ) {
    return `超远/预判狙杀${viewSuffix}`;
  }
  if (lower.includes('clutch') || lower.includes('low_hp')) {
    return `残血极限反杀${viewSuffix}`;
  }
  if (lower.includes('solo_outplay') || lower.includes('burst')) {
    return `高光单杀/爆发${viewSuffix}`;
  }
  if (lower.includes('tp_countergank') || lower.includes('teleport')) {
    return isPlayerView ? '千里支援落地自动切换追踪视角' : '千里支援英雄追踪视角';
  }
  return isPlayerView ? '精彩操作自动切换第一视角' : '英雄追踪视角';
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

export function makeSharePath(jobID: string, shareToken?: string, refCode?: string): string {
  const base = `/share/${encodeURIComponent(jobID)}`;
  const params = new URLSearchParams();
  if (shareToken) {
    params.set('t', shareToken);
  }
  const cleanRef = String(refCode || '').trim();
  if (cleanRef) {
    params.set('ref', cleanRef);
  }
  const qs = params.toString();
  return qs ? `${base}?${qs}` : base;
}

export function makeShareURL(jobID: string, shareToken?: string, refCode?: string): string {
  return `${window.location.origin}${makeSharePath(jobID, shareToken, refCode)}`;
}

export function appendShareTokenToMediaURL(url: string, shareToken?: string): string {
  if (!url || !shareToken) return url;
  // 仅对控制面相对路径追加 ?t=，不污染外链 CDN URL
  if (!url.startsWith('/api/jobs/')) return url;
  if (url.includes('share_token=') || url.includes('t=')) return url;
  const sep = url.includes('?') ? '&' : '?';
  return `${url}${sep}t=${encodeURIComponent(shareToken)}`;
}

export function fmtTimeInput(v: number | undefined | null): string {
  const raw = Math.max(0, Number(v) || 0);
  const rounded = Math.round(raw * 10) / 10;
  const totalInt = Math.floor(rounded);
  const frac = Math.round((rounded - totalInt) * 10);
  const h = Math.floor(totalInt / 3600);
  const m = Math.floor((totalInt % 3600) / 60);
  const s = totalInt % 60;
  const secStr = `${String(s).padStart(2, '0')}${frac > 0 ? `.${frac}` : ''}`;
  if (h > 0) {
    return `${h}:${String(m).padStart(2, '0')}:${secStr}`;
  }
  return `${String(m).padStart(2, '0')}:${secStr}`;
}

export function parseTimeSec(raw: string): number | null {
  const s = String(raw || '').trim();
  if (!s) return null;
  if (/^\d+(\.\d+)?$/.test(s)) return Number(s);
  const parts = s.split(':').map((x) => x.trim());
  if (parts.length !== 2 && parts.length !== 3) return Number.NaN;
  const secPartIdx = parts.length - 1;
  const nums = parts.map((p, idx) => {
    if (idx === secPartIdx) {
      return /^\d+(\.\d+)?$/.test(p) ? Number(p) : Number.NaN;
    }
    return /^\d+$/.test(p) ? Number(p) : Number.NaN;
  });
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
