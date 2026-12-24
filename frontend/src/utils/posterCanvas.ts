import QRCode from 'qrcode';
import type { CreatorRecapResponse } from '../types/api';

export interface SharePosterInput {
  jobId: string;
  matchId?: number;
  heroCn: string;
  kda?: string;
  win?: boolean;
  topLabelCn?: string;
  topSummary?: string;
  templateName?: string;
  posterUrl?: string;
  shareUrl: string;
}

export interface RecapPosterInput {
  nickname: string;
  periodLabel: string;
  recap: CreatorRecapResponse;
  referralUrl?: string;
}

function loadImageSafe(src: string, timeoutMs = 2500): Promise<HTMLImageElement | null> {
  if (!src || typeof Image === 'undefined') return Promise.resolve(null);
  return new Promise((resolve) => {
    let settled = false;
    const img = new Image();
    img.crossOrigin = 'anonymous';
    const timer = window.setTimeout(() => {
      if (!settled) {
        settled = true;
        resolve(null);
      }
    }, timeoutMs);
    img.onload = () => {
      if (!settled) {
        settled = true;
        window.clearTimeout(timer);
        resolve(img);
      }
    };
    img.onerror = () => {
      if (!settled) {
        settled = true;
        window.clearTimeout(timer);
        resolve(null);
      }
    };
    img.src = src;
  });
}

function drawRoundedRect(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
): void {
  const radius = Math.min(r, w / 2, h / 2);
  ctx.beginPath();
  ctx.moveTo(x + radius, y);
  ctx.lineTo(x + w - radius, y);
  ctx.quadraticCurveTo(x + w, y, x + w, y + radius);
  ctx.lineTo(x + w, y + h - radius);
  ctx.quadraticCurveTo(x + w, y + h, x + w - radius, y + h);
  ctx.lineTo(x + radius, y + h);
  ctx.quadraticCurveTo(x, y + h, x, y + h - radius);
  ctx.lineTo(x, y + radius);
  ctx.quadraticCurveTo(x, y, x + radius, y);
  ctx.closePath();
}

function wrapText(
  ctx: CanvasRenderingContext2D,
  text: string,
  x: number,
  y: number,
  maxWidth: number,
  lineHeight: number,
  maxLines = 2,
): number {
  const chars = Array.from(text || '');
  let line = '';
  let currY = y;
  let lineCount = 0;

  for (let i = 0; i < chars.length; i += 1) {
    const testLine = line + chars[i];
    const measured = typeof ctx.measureText === 'function' ? ctx.measureText(testLine).width : testLine.length * 14;
    if (measured > maxWidth && line.length > 0) {
      lineCount += 1;
      if (lineCount >= maxLines) {
        ctx.fillText(`${line.slice(0, Math.max(1, line.length - 1))}…`, x, currY);
        return currY + lineHeight;
      }
      ctx.fillText(line, x, currY);
      line = chars[i];
      currY += lineHeight;
    } else {
      line = testLine;
    }
  }
  if (line) {
    ctx.fillText(line, x, currY);
    currY += lineHeight;
  }
  return currY;
}

function drawQrBadge(
  ctx: CanvasRenderingContext2D,
  url: string,
  x: number,
  y: number,
  size: number,
): void {
  if (!url) return;
  try {
    const qr = QRCode.create(url, { errorCorrectionLevel: 'M' });
    const count = qr.modules.size;
    if (!count) return;
    const pad = 8;
    drawRoundedRect(ctx, x - pad, y - pad, size + pad * 2, size + pad * 2, 12);
    ctx.fillStyle = '#ffffff';
    ctx.fill();

    const cell = size / count;
    ctx.fillStyle = '#0b0d13';
    for (let row = 0; row < count; row += 1) {
      for (let col = 0; col < count; col += 1) {
        if (qr.modules.get(row, col)) {
          ctx.fillRect(x + col * cell, y + row * cell, Math.ceil(cell), Math.ceil(cell));
        }
      }
    }
  } catch {
    // ignore QR draw failure
  }
}

export async function generateSharePosterPNG(
  input: SharePosterInput,
): Promise<{ dataUrl: string; filename: string }> {
  const width = 900;
  const height = 1200;
  const canvas = document.createElement('canvas');
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext('2d');

  if (ctx) {
    // 背景底色
    const bgGrad = ctx.createLinearGradient(0, 0, width, height);
    bgGrad.addColorStop(0, '#161018');
    bgGrad.addColorStop(0.5, '#0b0d14');
    bgGrad.addColorStop(1, '#050608');
    ctx.fillStyle = bgGrad;
    ctx.fillRect(0, 0, width, height);

    // 可选绘制封面/海报背景图
    if (input.posterUrl) {
      const bgImg = await loadImageSafe(input.posterUrl);
      if (bgImg) {
        ctx.save();
        ctx.globalAlpha = 0.42;
        ctx.drawImage(bgImg, 0, 0, width, 620);
        ctx.restore();
      }
    }

    // 暗角渐变融合层
    const fadeGrad = ctx.createLinearGradient(0, 120, 0, 660);
    fadeGrad.addColorStop(0, 'rgba(5, 6, 8, 0.15)');
    fadeGrad.addColorStop(0.7, 'rgba(8, 10, 16, 0.85)');
    fadeGrad.addColorStop(1, '#080a10');
    ctx.fillStyle = fadeGrad;
    ctx.fillRect(0, 0, width, 660);

    // 顶部品牌条
    ctx.fillStyle = '#f0b849';
    ctx.font = 'bold 22px sans-serif';
    ctx.fillText('DOTAMOMENT · 电竞高光战报', 56, 72);

    ctx.fillStyle = 'rgba(255,255,255,0.6)';
    ctx.font = '18px monospace';
    if (input.matchId) {
      ctx.fillText(`MATCH #${input.matchId}`, 56, 104);
    }

    // 英雄 + 胜负 + KDA 主卡片
    drawRoundedRect(ctx, 48, 500, width - 96, 360, 24);
    ctx.fillStyle = 'rgba(18, 21, 32, 0.92)';
    ctx.fill();
    ctx.strokeStyle = 'rgba(240, 184, 73, 0.35)';
    ctx.lineWidth = 2;
    ctx.stroke();

    ctx.fillStyle = '#ffffff';
    ctx.font = 'bold 58px sans-serif';
    ctx.fillText(input.heroCn || 'Dota 2 高光时刻', 84, 588);

    if (typeof input.win === 'boolean') {
      const winLabel = input.win ? 'VICTORY · 胜利' : 'DEFEAT · 惜败';
      drawRoundedRect(ctx, 84, 612, 180, 38, 19);
      ctx.fillStyle = input.win ? 'rgba(48, 209, 141, 0.2)' : 'rgba(239, 83, 80, 0.2)';
      ctx.fill();
      ctx.fillStyle = input.win ? '#30d18d' : '#ff8a87';
      ctx.font = 'bold 18px sans-serif';
      ctx.fillText(winLabel, 106, 637);
    }

    if (input.kda) {
      ctx.fillStyle = '#f0b849';
      ctx.font = 'bold 52px monospace';
      ctx.fillText(`KDA  ${input.kda}`, 84, 720);
    }

    // 头号高光胶囊 + 战况摘要
    const highlightLabel = input.topLabelCn || '高光名场面';
    drawRoundedRect(ctx, 84, 748, 260, 42, 21);
    ctx.fillStyle = 'rgba(229, 72, 77, 0.25)';
    ctx.fill();
    ctx.fillStyle = '#ffd479';
    ctx.font = 'bold 20px sans-serif';
    ctx.fillText(`★ ${highlightLabel}`, 104, 776);

    if (input.topSummary) {
      ctx.fillStyle = 'rgba(255, 255, 255, 0.84)';
      ctx.font = '22px sans-serif';
      wrapText(ctx, input.topSummary, 84, 824, width - 172, 32, 2);
    }

    // 底部裂变引流与链接徽章
    drawRoundedRect(ctx, 48, 900, width - 96, 232, 24);
    ctx.fillStyle = 'rgba(255, 255, 255, 0.04)';
    ctx.fill();
    ctx.strokeStyle = 'rgba(255, 255, 255, 0.1)';
    ctx.lineWidth = 1.5;
    ctx.stroke();

    ctx.fillStyle = '#ffffff';
    ctx.font = 'bold 30px sans-serif';
    ctx.fillText('扫码观看完整高清高光 · 一键做同款', 84, 962);

    ctx.fillStyle = 'rgba(255, 255, 255, 0.65)';
    ctx.font = '20px sans-serif';
    ctx.fillText(
      input.templateName ? `同款模板：${input.templateName}` : '输入 Dota 2 好友代码，AI 自动识别暴走/团战',
      84,
      1004,
    );

    ctx.fillStyle = '#38bdf8';
    ctx.font = '18px monospace';
    wrapText(ctx, input.shareUrl, 84, 1054, width - 340, 26, 2);

    drawQrBadge(ctx, input.shareUrl, width - 230, 940, 148);
  }

  let dataUrl = '';
  try {
    dataUrl = canvas.toDataURL('image/png');
  } catch {
    dataUrl = 'data:image/png;base64,';
  }
  const safeId = String(input.jobId || 'highlight').replace(/[^a-zA-Z0-9_-]/g, '');
  return {
    dataUrl,
    filename: `dotamoment-poster-${safeId}.png`,
  };
}

export async function generateRecapPosterPNG(
  input: RecapPosterInput,
): Promise<{ dataUrl: string; filename: string }> {
  const width = 900;
  const height = 1120;
  const canvas = document.createElement('canvas');
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext('2d');

  if (ctx) {
    const bgGrad = ctx.createLinearGradient(0, 0, width, height);
    bgGrad.addColorStop(0, '#17121e');
    bgGrad.addColorStop(0.55, '#0b0d15');
    bgGrad.addColorStop(1, '#050608');
    ctx.fillStyle = bgGrad;
    ctx.fillRect(0, 0, width, height);

    ctx.fillStyle = '#f0b849';
    ctx.font = 'bold 22px sans-serif';
    ctx.fillText(`DOTAMOMENT · 创作者高光名片 (${input.periodLabel})`, 56, 74);

    ctx.fillStyle = '#ffffff';
    ctx.font = 'bold 48px sans-serif';
    ctx.fillText(input.nickname || 'Dota 2 创作者', 56, 142);

    // 4 KPI Cards
    const kpis = [
      { label: '总成片', val: String(input.recap.done_jobs ?? 0) },
      { label: '总高光片段', val: String(input.recap.total_clips ?? 0) },
      { label: '累计浏览', val: String(input.recap.total_views ?? 0) },
      { label: '累计获赞', val: String(input.recap.total_likes ?? 0) },
    ];
    kpis.forEach((k, idx) => {
      const boxW = 186;
      const x = 56 + idx * 200;
      drawRoundedRect(ctx, x, 186, boxW, 118, 18);
      ctx.fillStyle = 'rgba(255,255,255,0.05)';
      ctx.fill();
      ctx.strokeStyle = 'rgba(255,255,255,0.12)';
      ctx.lineWidth = 1.5;
      ctx.stroke();

      ctx.fillStyle = 'rgba(255,255,255,0.6)';
      ctx.font = '18px sans-serif';
      ctx.fillText(k.label, x + 20, 224);

      ctx.fillStyle = idx === 3 ? '#f0b849' : '#ffffff';
      ctx.font = 'bold 38px monospace';
      ctx.fillText(k.val, x + 20, 276);
    });

    // Top 3 本命英雄
    ctx.fillStyle = '#f0b849';
    ctx.font = 'bold 24px sans-serif';
    ctx.fillText('TOP 3 本命高光英雄', 56, 368);

    const heroes = (input.recap.top_heroes || []).slice(0, 3);
    if (heroes.length === 0) {
      ctx.fillStyle = 'rgba(255,255,255,0.55)';
      ctx.font = '20px sans-serif';
      ctx.fillText('暂无足够对局数据，快去生成第一条高光大片吧！', 56, 416);
    } else {
      heroes.forEach((h, idx) => {
        const y = 392 + idx * 78;
        drawRoundedRect(ctx, 56, y, width - 112, 64, 14);
        ctx.fillStyle = 'rgba(255,255,255,0.04)';
        ctx.fill();

        ctx.fillStyle = '#ffffff';
        ctx.font = 'bold 24px sans-serif';
        ctx.fillText(`${idx + 1}. ${h.hero_cn || h.hero_name}`, 80, y + 40);

        const winRate = h.count > 0 ? Math.round((h.wins / h.count) * 100) : 0;
        ctx.fillStyle = '#30d18d';
        ctx.font = '20px monospace';
        ctx.fillText(
          `${h.count} 场 · 胜率 ${winRate}% · 场均 ${Number(h.avg_kills || 0).toFixed(1)} 杀`,
          380,
          y + 40,
        );
      });
    }

    // Top 3 名场面
    ctx.fillStyle = '#f0b849';
    ctx.font = 'bold 24px sans-serif';
    ctx.fillText('TOP 3 封神名场面', 56, 678);

    const clips = (input.recap.top_clips || []).slice(0, 3);
    if (clips.length === 0) {
      ctx.fillStyle = 'rgba(255,255,255,0.55)';
      ctx.font = '20px sans-serif';
      ctx.fillText('暂无封神片段记录', 56, 724);
    } else {
      clips.forEach((c, idx) => {
        const y = 702 + idx * 92;
        drawRoundedRect(ctx, 56, y, width - 112, 78, 14);
        ctx.fillStyle = 'rgba(229, 72, 77, 0.1)';
        ctx.fill();

        ctx.fillStyle = '#ffd479';
        ctx.font = 'bold 22px sans-serif';
        ctx.fillText(
          `${idx + 1}. ${c.hero_cn} · ${c.label_cn}  (评分 ${Math.round(c.score)})`,
          80,
          y + 34,
        );

        ctx.fillStyle = 'rgba(255,255,255,0.72)';
        ctx.font = '18px sans-serif';
        ctx.fillText(
          (c.summary || `比赛 #${c.match_id}`).slice(0, 42),
          80,
          y + 62,
        );
      });
    }

    ctx.fillStyle = 'rgba(255,255,255,0.5)';
    ctx.font = '18px sans-serif';
    ctx.fillText(
      input.referralUrl ? `DotaMoment · ${input.referralUrl}` : 'DotaMoment · 一局高光，一键成片',
      56,
      1068,
    );

    if (input.referralUrl) {
      drawQrBadge(ctx, input.referralUrl, width - 172, 968, 112);
    }
  }

  let dataUrl = '';
  try {
    dataUrl = canvas.toDataURL('image/png');
  } catch {
    dataUrl = 'data:image/png;base64,';
  }
  return {
    dataUrl,
    filename: `dotamoment-recap-${input.recap.days || 'all'}.png`,
  };
}

export function downloadCanvasDataURL(dataUrl: string, filename: string): void {
  if (!dataUrl || typeof document === 'undefined') return;
  const link = document.createElement('a');
  link.href = dataUrl;
  link.download = filename;
  link.style.display = 'none';
  document.body.appendChild(link);
  link.click();
  link.remove();
}
