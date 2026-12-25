import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { TemplatePicker } from '../components/TemplatePicker';
import type { Template } from '../types/api';

const MOCK_TEMPLATES: Template[] = [
  {
    id: 'cinema-combat-16x9',
    name: '电影级战斗混剪 (16:9)',
    description: '16:9 横屏电影级混剪',
    aspect: '16:9',
    width: 1920,
    height: 1080,
    fps: 60,
    is_default: true,
    has_sample: true,
    sample_url: '/api/templates/cinema-combat-16x9/sample',
    poster_url: '/api/templates/cinema-combat-16x9/poster',
  },
  {
    id: 'combat-rush-9x16',
    name: '极速高能战斗剪辑 (9:16)',
    description: '9:16 竖屏快剪',
    aspect: '9:16',
    width: 1080,
    height: 1920,
    fps: 60,
    is_default: false,
    has_sample: true,
    sample_url: '/api/templates/combat-rush-9x16/sample',
    poster_url: '/api/templates/combat-rush-9x16/poster',
  },
  {
    id: 'phonk-montage-9x16',
    name: 'Phonk 暗黑踩点 (9:16)',
    description: '9:16 Phonk Edit',
    aspect: '9:16',
    width: 1080,
    height: 1920,
    fps: 60,
    is_default: false,
    has_sample: true,
    sample_url: '/api/templates/phonk-montage-9x16/sample',
    poster_url: '/api/templates/phonk-montage-9x16/poster',
  },
];

function getCard(templateId: string): HTMLElement {
  const card = document.querySelector<HTMLElement>(`[data-template-id="${templateId}"]`);
  if (!card) {
    throw new Error(`Card not found for template ${templateId}`);
  }
  return card;
}

describe('TemplatePicker', () => {
  it('highlights the currently previewed template card and updates active state when switching previews', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onClose = vi.fn();

    render(
      <TemplatePicker
        open
        templates={MOCK_TEMPLATES}
        selectedId="cinema-combat-16x9"
        premiumTemplateIds={['phonk-montage-9x16']}
        onSelect={onSelect}
        onClose={onClose}
      />,
    );

    const card1 = getCard('cinema-combat-16x9');
    const card2 = getCard('combat-rush-9x16');
    const card3 = getCard('phonk-montage-9x16');

    // 未打开预览时，默认已选模板保持主高亮样式
    expect(card1).toHaveAttribute('data-selected', 'true');
    expect(card1).toHaveAttribute('data-previewing', 'false');
    expect(card1.className).toContain('border-[#e5484d]');
    expect(card2).toHaveAttribute('data-previewing', 'false');

    // 点击第二个模板的“播样片”，激活样式切换到第二个模板
    await user.click(within(card2).getByRole('button', { name: '播样片' }));

    expect(screen.getByText('样片播放：极速高能战斗剪辑 (9:16)')).toBeInTheDocument();
    expect(card2).toHaveAttribute('data-previewing', 'true');
    expect(card2.className).toContain('border-[#f0b849]');
    expect(within(card2).getByRole('button', { name: '预览中' })).toHaveAttribute(
      'aria-pressed',
      'true',
    );
    expect(within(card2).getByRole('button', { name: '预览中' }).className).toContain('gold');

    // 第一个模板降级为柔和已选状态，不再抢占当前预览高亮
    expect(card1).toHaveAttribute('data-previewing', 'false');
    expect(card1.className).toContain('border-[#e5484d]/35');
    expect(within(card1).getByRole('button', { name: '播样片' })).toHaveAttribute(
      'aria-pressed',
      'false',
    );

    // 切换预览到第三个模板时，高亮跟随移动到第三个模板
    await user.click(within(card3).getByRole('button', { name: '播样片' }));

    expect(screen.getByText('样片播放：Phonk 暗黑踩点 (9:16)')).toBeInTheDocument();
    expect(card2).toHaveAttribute('data-previewing', 'false');
    expect(card2.className).not.toContain('border-[#f0b849]');
    expect(card3).toHaveAttribute('data-previewing', 'true');
    expect(card3.className).toContain('border-[#f0b849]');

    // 收起样片后，当前仍在右侧查看第三个模板，因此第三个模板保持高亮；点回第一个模板才恢复默认已选主高亮
    await user.click(screen.getByRole('button', { name: '收起样片' }));

    expect(card3).toHaveAttribute('data-previewing', 'false');
    expect(card3).toHaveAttribute('data-focused', 'true');
    expect(card3.className).toContain('border-[#f0b849]');
    expect(card1.className).toContain('border-[#e5484d]/35');

    // 点击第一个模板卡片主体，右侧与左侧高亮同步回到第一个模板
    await user.click(card1);
    expect(card1).toHaveAttribute('data-focused', 'true');
    expect(card1.className).toContain('border-[#e5484d]');
    expect(card1.className).not.toContain('border-[#e5484d]/35');
    expect(card3).toHaveAttribute('data-focused', 'false');
    expect(card3.className).not.toContain('border-[#f0b849]');
  });

  it('activates consistent highlight immediately when clicking anywhere on a template card (including action row whitespace)', async () => {
    const user = userEvent.setup();

    render(
      <TemplatePicker
        open
        templates={MOCK_TEMPLATES}
        selectedId="cinema-combat-16x9"
        premiumTemplateIds={['phonk-montage-9x16']}
        onSelect={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    const card1 = getCard('cinema-combat-16x9');
    const card2 = getCard('combat-rush-9x16');
    const card3 = getCard('phonk-montage-9x16');

    // 点击卡片 3 的底部按钮行空白区域（非按钮本身），应整个卡片可点击切换并立即激活高亮
    const actionRow = within(card3).getByRole('button', { name: '选用' }).parentElement!;
    await user.click(actionRow);

    expect(card3).toHaveAttribute('data-focused', 'true');
    expect(card3.className).toContain('border-[#f0b849]');
    expect(within(card3).getByText('查看中')).toBeInTheDocument();
    expect(card1.className).toContain('border-[#e5484d]/35');
    expect(screen.getByTestId('template-detail-panel')).toHaveTextContent('Phonk 暗黑踩点 (9:16)');

    // 点击卡片 2 的封面图片区域（非中间播放按钮），同样只切换查看并激活高亮
    await user.click(within(card2).getByAltText('极速高能战斗剪辑 (9:16) 样片封面'));
    expect(card2).toHaveAttribute('data-focused', 'true');
    expect(card2).toHaveAttribute('data-previewing', 'false');
    expect(card2.className).toContain('border-[#f0b849]');
    expect(card3.className).not.toContain('border-[#f0b849]');
  });

  it('preserves active preview state even when templates prop array reference changes', async () => {
    const user = userEvent.setup();

    const { rerender } = render(
      <TemplatePicker
        open
        templates={MOCK_TEMPLATES}
        selectedId="cinema-combat-16x9"
        premiumTemplateIds={[]}
        onSelect={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    await user.click(within(getCard('combat-rush-9x16')).getByRole('button', { name: '播样片' }));
    expect(getCard('combat-rush-9x16')).toHaveAttribute('data-previewing', 'true');

    // 传入新的数组引用（例如父组件轮询重渲染），不应重置当前预览
    rerender(
      <TemplatePicker
        open
        templates={[...MOCK_TEMPLATES]}
        selectedId="cinema-combat-16x9"
        premiumTemplateIds={[]}
        onSelect={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    expect(getCard('combat-rush-9x16')).toHaveAttribute('data-previewing', 'true');
    expect(screen.getByText('样片播放：极速高能战斗剪辑 (9:16)')).toBeInTheDocument();
  });

  it('uses two-column detail panel to show full unclipped description and inspect templates without sample', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onClose = vi.fn();
    const longDesc =
      '赛事直播级纯享横屏集锦：自然通透调色 + 轻度 0.72x 高潮特写推镜（保留流畅操作观感）+ 无闪白无震屏 + 动态战况解说条 + 智能音频避让与响度标准化，适合 B站/YouTube 深度复盘与赛事向观看。';

    const listWithProCast: Template[] = [
      ...MOCK_TEMPLATES,
      {
        id: 'pro-cast-16x9',
        name: '赛事纯享解说 (16:9)',
        description: longDesc,
        aspect: '16:9',
        width: 1920,
        height: 1080,
        fps: 60,
        is_default: false,
        default_bgm: 'epic',
        editing_mode: 'cinema_montage',
        is_montage: true,
        callout_enabled: true,
        has_sample: false,
      },
    ];

    render(
      <TemplatePicker
        open
        templates={listWithProCast}
        selectedId="cinema-combat-16x9"
        premiumTemplateIds={['phonk-montage-9x16']}
        onSelect={onSelect}
        onClose={onClose}
      />,
    );

    // 点击无样片的模板卡片应切到右侧详情舞台展示完整描述，而不是误关闭弹窗
    const proCard = getCard('pro-cast-16x9');
    await user.click(proCard);
    expect(onSelect).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();

    const detailPanel = screen.getByTestId('template-detail-panel');
    expect(within(detailPanel).getByTestId('template-detail-description')).toHaveTextContent(
      longDesc,
    );
    expect(detailPanel).toHaveTextContent('支持战况解说条');

    // 在右侧点击主 CTA 才确认选用并关闭
    await user.click(within(detailPanel).getByRole('button', { name: '选用此模板并关闭' }));
    expect(onSelect).toHaveBeenCalledWith('pro-cast-16x9');
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
