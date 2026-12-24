import { describe, expect, it } from 'vitest';
import type { Job, RecentMatch } from '../miniprogram/types/api';
import {
  billingStateText,
  buildShareCardTitle,
  buildSharePagePath,
  buildSubscribePagePath,
  fmtRelativeTime,
  fmtSec,
  fmtYuan,
  formatKDA,
  formatMatchKDA,
  gameModeText,
  getMatchHighlightBadges,
  heroDisplay,
  isHighKillMatch,
  isMatchHighlightWorthy,
  ledgerKindText,
  orderStatusText,
  parseSteam32,
  planNameText,
  stageText,
  statusText,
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
    expect(stageText('detecting_highlights')).toBe('识别高光');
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
});
