import { describe, expect, it } from 'vitest';
import type { Job, RecentMatch } from '../miniprogram/types/api';
import { registerTemplateNames } from '../miniprogram/services/catalog';
import {
  activePipelineStep,
  billingStateText,
  buildShareCardTitle,
  buildSharePagePath,
  buildShareTimelineQuery,
  buildSubscribePagePath,
  fmtDateTimeValue,
  fmtRelativeTime,
  fmtSec,
  fmtYuan,
  formatElapsedClock,
  formatEta,
  formatKDA,
  formatLedgerEntry,
  formatMatchKDA,
  friendlyPreviewError,
  gameModeText,
  getMatchHighlightBadges,
  heroDisplay,
  isHighKillMatch,
  isMatchHighlightWorthy,
  ledgerKindText,
  orderStatusText,
  parseSceneParams,
  parseSteam32,
  planNameText,
  stageHelperHint,
  stageText,
  statusText,
  templateNameText,
} from '../miniprogram/services/format';

describe('services/format', () => {
  it('detects high-kill (>=10), win, and valid replay highlight badges accurately', () => {
    const godlikeWin: RecentMatch = {
      match_id: 1,
      hero_id: 11,
      hero_cn: '影魔',
      win: true,
      kills: 18,
      deaths: 2,
      assists: 9,
      duration: 2145,
      start_time: 1734600000,
      game_mode: 22,
      replay_expired: false,
    };

    expect(isHighKillMatch(godlikeWin)).toBe(true);
    expect(isMatchHighlightWorthy(godlikeWin)).toBe(true);
    expect(formatMatchKDA(godlikeWin)).toBe('18/2/9');
    expect(getMatchHighlightBadges(godlikeWin).map((b) => b.key)).toEqual([
      'win',
      'high_kill',
      'valid_replay',
    ]);

    const expiredLoss: RecentMatch = {
      ...godlikeWin,
      win: false,
      kills: 4,
      replay_expired: true,
    };
    expect(isHighKillMatch(expiredLoss)).toBe(false);
    expect(isMatchHighlightWorthy(expiredLoss)).toBe(false);
    expect(getMatchHighlightBadges(expiredLoss).map((b) => b.key)).toEqual(['loss', 'expired']);
  });

  it('formats duration, relative time, yuan currency, and Chinese status labels', () => {
    expect(fmtSec(65)).toBe('1:05');
    expect(fmtSec(3661)).toBe('1:01:01');
    expect(fmtYuan(1990)).toBe('¥19.90');
    expect(fmtYuan(0)).toBe('¥0.00');

    const nowMs = 1734600000 * 1000;
    expect(fmtRelativeTime(1734600000 - 30, nowMs)).toBe('刚刚');
    expect(fmtRelativeTime(1734600000 - 600, nowMs)).toBe('10 分钟前');
    expect(fmtRelativeTime(1734600000 - 7200, nowMs)).toBe('2 小时前');
    expect(fmtRelativeTime(1734600000 - 86400 * 3, nowMs)).toBe('3 天前');

    expect(statusText('rendering')).toBe('渲染中');
    expect(statusText('cancelled')).toBe('已取消');
    expect(stageText('detecting_highlights')).toBe('智能识别高光');
    expect(stageText('requeued_lease_timeout')).toBe('渲染超时重试中');
    expect(stageText('storing')).toBe('正在归档成片');
    expect(billingStateText('sub_quota')).toBe('月卡免扣');
    expect(ledgerKindText('referral_reward')).toBe('邀请返点');
    expect(orderStatusText('paid')).toBe('已支付');
    expect(planNameText('creator_monthly')).toBe('创作者月卡');
    expect(gameModeText(22, 7)).toBe('天梯全选');
    expect(gameModeText(22, 0)).toBe('普通全选');
    expect(gameModeText(3, 7)).toBe('天梯随机征召');
    expect(gameModeText(23, 0)).toBe('快速模式');
    expect(gameModeText(2, 9)).toBe('勇士联赛 · 队长模式');
    expect(gameModeText(2, 2)).toBe('锦标赛 · 队长模式');
    expect(gameModeText(22)).toBe('天梯/全选');
  });

  it('parses Steam32 and auto-converts Steam64 IDs safely', () => {
    expect(parseSteam32('139876032')).toBe(139876032);
    expect(parseSteam32('76561198100141760')).toBe(139876032);
    expect(parseSteam32('0')).toBeNull();
    expect(parseSteam32('abc')).toBeNull();
    expect(parseSteam32('-12')).toBeNull();
  });

  it('builds share paths, subscribe page_path (no leading slash), and share card titles', () => {
    expect(buildSharePagePath('j_1', 'tok_x', 'dm88')).toBe(
      '/pages/share/index?id=j_1&t=tok_x&ref=DM88',
    );
    expect(buildSubscribePagePath('j_1', 'tok_x')).toBe('pages/share/index?id=j_1&t=tok_x');

    const job: Job = {
      job_id: 'j_1',
      match_id: 777001,
      steam32_id: 139876032,
      template_id: 'douyin-headline-9x16',
      priority: 1,
      queue_position: 0,
      status: 'done',
      stage: 'rendered',
      progress: 100,
      highlights: {
        match_id: 777001,
        steam32_id: 139876032,
        player_slot: 0,
        hero_name: 'npc_dota_hero_nevermore',
        hero_cn: '影魔',
        kills: 18,
        deaths: 2,
        assists: 9,
        tick_rate: 30,
        replay_url: '',
        clips: [],
      },
      created_at: '2026-12-19T12:00:00Z',
      updated_at: '2026-12-19T12:02:00Z',
    };

    expect(heroDisplay(job.highlights)).toBe('影魔');
    expect(formatKDA(job.highlights)).toBe('18/2/9');
    expect(buildShareCardTitle(job)).toBe('【高杀高光】影魔 18/2/9 · Dota 2 高光集锦');
  });

  it('parses Mini Program QR code scene params (plain, URL-encoded, double-encoded, and compact r=CODE)', () => {
    expect(parseSceneParams('id=job_1&t=tok_a&ref=dm88')).toEqual({
      id: 'job_1',
      t: 'tok_a',
      ref: 'DM88',
      raw: { id: 'job_1', t: 'tok_a', ref: 'dm88' },
    });

    expect(parseSceneParams(encodeURIComponent('id=job_2&t=tok_b&ref=inv01'))).toEqual({
      id: 'job_2',
      t: 'tok_b',
      ref: 'INV01',
      raw: { id: 'job_2', t: 'tok_b', ref: 'inv01' },
    });

    expect(parseSceneParams(encodeURIComponent(encodeURIComponent('j=job_3&t=tok_c&r=abc99')))).toEqual({
      id: 'job_3',
      t: 'tok_c',
      ref: 'ABC99',
      raw: { j: 'job_3', t: 'tok_c', r: 'abc99' },
    });

    expect(parseSceneParams('r=solo77')).toEqual({
      id: '',
      t: '',
      ref: 'SOLO77',
      raw: { r: 'solo77' },
    });

    expect(parseSceneParams('')).toEqual({ id: '', t: '', ref: '', raw: {} });
    expect(parseSceneParams(undefined)).toEqual({ id: '', t: '', ref: '', raw: {} });
  });

  it('maps template IDs to friendly Chinese names from runtime registry with sensible fallback', () => {
    expect(templateNameText('cinema-combat-16x9')).toBe('电影级战斗混剪 (16:9)');
    expect(templateNameText('combat-rush-9x16')).toBe('极速高能战斗剪辑 (9:16)');
    expect(templateNameText('phonk-montage-9x16')).toBe('Phonk 暗黑踩点 (9:16)');
    expect(templateNameText('pro-cast-16x9')).toBe('赛事纯享解说 (16:9)');
    expect(templateNameText('vertical-hype-9x16')).toBe('竖屏高燃风 (9:16)');
    registerTemplateNames([{ id: 'esports-clean-16x9', name: '电竞简洁风 (16:9)' }]);
    expect(templateNameText('esports-clean-16x9')).toBe('电竞简洁风 (16:9)');
    expect(templateNameText('future-style-9x16')).toBe('future-style-9x16 (9:16)');
    expect(templateNameText('custom-tpl')).toBe('custom-tpl');
  });

  it('formats double-entry ledger rows naturally (never green +0 for freeze/settle) and builds timeline query', () => {
    const freeze = formatLedgerEntry({
      kind: 'freeze',
      delta_balance: -15,
      delta_frozen: 15,
      balance_after: 85,
      frozen_after: 15,
    });
    expect(freeze.title).toBe('预扣冻结');
    expect(freeze.deltaText).toBe('冻结 15');
    expect(freeze.tone).toBe('warn');
    expect(freeze.balanceSummary).toContain('冻结中 15');

    const settle = formatLedgerEntry({
      kind: 'settle',
      delta_balance: 0,
      delta_frozen: -15,
      balance_after: 85,
      frozen_after: 0,
    });
    expect(settle.title).toBe('渲染结算');
    expect(settle.deltaText).toBe('核销 15');
    expect(settle.tone).toBe('muted');
    expect(settle.deltaText).not.toBe('+0');

    const refund = formatLedgerEntry({
      kind: 'refund',
      delta_balance: 15,
      delta_frozen: -15,
      balance_after: 100,
      frozen_after: 0,
    });
    expect(refund.title).toBe('任务退还');
    expect(refund.deltaText).toBe('+15');
    expect(refund.tone).toBe('ok');

    const clawback = formatLedgerEntry({
      kind: 'admin_refund',
      delta_balance: -100,
      delta_frozen: 0,
      balance_after: 0,
      frozen_after: 0,
    });
    expect(clawback.title).toBe('退款扣回');
    expect(clawback.deltaText).toBe('-100');
    expect(clawback.tone).toBe('bad');

    const topup = formatLedgerEntry({
      kind: 'topup',
      delta_balance: 100,
      delta_frozen: 0,
      balance_after: 100,
      frozen_after: 0,
    });
    expect(topup.title).toBe('积分充值');
    expect(topup.deltaText).toBe('+100');
    expect(topup.tone).toBe('ok');

    expect(buildShareTimelineQuery('j_1', 'tok_x', 'dm88')).toBe('id=j_1&t=tok_x&ref=DM88');
    expect(fmtDateTimeValue(1734600000)).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
    expect(fmtDateTimeValue(null)).toBe('—');
  });

  it('formats Stage 1/2 pipeline steps, ETA, elapsed clock, and friendly preview errors', () => {
    expect(activePipelineStep('analyzing', 'downloading_replay')).toBe(1);
    expect(activePipelineStep('ready_to_render', 'highlights_ready')).toBe(2);
    expect(activePipelineStep('rendering', 'recording')).toBe(3);
    expect(activePipelineStep('rendering', 'compositing')).toBe(4);

    expect(formatEta(0)).toBe('');
    expect(formatEta(25)).toBe('约 1 分钟内');
    expect(formatEta(140)).toBe('约 3 分钟');
    expect(formatElapsedClock(75)).toBe('01:15');

    expect(stageHelperHint('downloading_replay', 'analyzing', '已下载 30.0 MiB / 90.0 MiB')).toBe(
      '已下载 30.0 MiB / 90.0 MiB',
    );
    expect(stageHelperHint('syncing_replay_meta', 'analyzing')).toContain('OpenDota');
    expect(friendlyPreviewError('OpenDota 429')).toContain('1 分钟');
  });
});
