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
  },

  goBackToStudio() {
    wx.switchTab({ url: '/pages/studio/index' });
  },
});
