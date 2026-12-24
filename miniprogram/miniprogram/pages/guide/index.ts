import type { DotaMomentGlobalData } from '../../app';
import { saveStoredSteam32 } from '../../services/auth';
import { parseSteam32 } from '../../services/format';
import { getDefaultAdapter } from '../../services/wx_adapter';

interface GuideStep {
  num: string;
  title: string;
  desc: string;
  tip?: string;
}

const GUIDE_STEPS: GuideStep[] = [
  {
    num: '1',
    title: '打开 Dota 2 客户端设置',
    desc: '进入 Dota 2 主界面，点击左上角齿轮图标打开「设置」，切换到顶部的「社交」标签页。',
    tip: '路径：设置（齿轮） → 社交 → 隐私设置',
  },
  {
    num: '2',
    title: '勾选「公开比赛数据」',
    desc: '找到「公开比赛数据 (Expose Public Match Data)」选项并勾选开启。开启后新完成的对局会自动同步至 OpenDota 与 DotaMoment。',
    tip: '提示：Valve 录像文件通常保留约 7–14 天，建议赛后及时生成高光。',
  },
  {
    num: '3',
    title: '复制你的 Steam32 好友 ID',
    desc: '回到 Dota 2 主界面，点击右上角头像进入个人资料，在昵称下方即可看到一串数字「好友 ID」（即 Steam32 ID），粘贴回工作台即可查询近 20 场战绩。',
    tip: '如果已有具体对局编号，也可以直接在工作台底部手动输入 Match ID。',
  },
];

Page({
  data: {
    steps: GUIDE_STEPS,
    verifyInput: '',
    parsedSteam32: 0,
    isConvertedFromSteam64: false,
    verifyError: '',
  },

  onVerifyInput(e: WechatMiniprogram.CustomEvent<{ value: string }>) {
    const raw = e.detail.value || '';
    const trimmed = raw.trim();
    if (!trimmed) {
      this.setData({
        verifyInput: '',
        parsedSteam32: 0,
        isConvertedFromSteam64: false,
        verifyError: '',
      });
      return;
    }

    const parsed = parseSteam32(trimmed);
    if (parsed !== null) {
      const converted = trimmed.length >= 16 && String(parsed) !== trimmed;
      this.setData({
        verifyInput: raw,
        parsedSteam32: parsed,
        isConvertedFromSteam64: converted,
        verifyError: '',
      });
    } else {
      this.setData({
        verifyInput: raw,
        parsedSteam32: 0,
        isConvertedFromSteam64: false,
        verifyError: '格式无效：请输入纯数字 Steam32（好友 ID）或 17 位 Steam64 ID',
      });
    }
  },

  handleFillToStudio() {
    const steam32 = this.data.parsedSteam32;
    if (!steam32 || steam32 <= 0) return;

    const adapter = getDefaultAdapter();
    saveStoredSteam32(steam32, adapter);
    try {
      const app = getApp<DotaMomentGlobalData>();
      if (app?.globalData) {
        app.globalData.pendingSteam32 = String(steam32);
      }
    } catch {
      // ignore if getApp is unavailable
    }
    wx.switchTab({ url: '/pages/studio/index' });
  },

  goBackToStudio() {
    wx.switchTab({ url: '/pages/studio/index' });
  },

  onShareAppMessage(): WechatMiniprogram.CustomShareContent {
    return {
      title: 'DotaMoment · 3 步开启 Dota 2 公开战绩与查找 Steam32 教程',
      path: '/pages/guide/index',
    };
  },
});
