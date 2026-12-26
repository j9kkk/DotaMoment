import { act, fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { BgmPicker } from '../components/BgmPicker';
import { seedBgmCatalog } from '../services/templates';
import type { BgmCatalogItem } from '../types/api';

class MockAudio {
  static instances: MockAudio[] = [];
  src: string;
  volume = 1;
  currentTime = 0;
  duration = 96;
  onloadedmetadata: (() => void) | null = null;
  ontimeupdate: (() => void) | null = null;
  onended: (() => void) | null = null;
  onerror: (() => void) | null = null;
  play = vi.fn().mockResolvedValue(undefined);
  pause = vi.fn();

  constructor(url: string) {
    this.src = url;
    MockAudio.instances.push(this);
  }
}

const RICH_CATALOG: BgmCatalogItem[] = [
  {
    id: 'epic',
    name: '史诗战鼓 · Battle Theme A',
    genre: 'orchestral_epic',
    mood: 'epic',
    bpm: 146,
    duration_sec: 95.85,
    preview_url: '/api/assets/bgm/epic',
  },
  {
    id: 'edm',
    name: '疾速电音 · Black Diamond',
    genre: 'edm_dnb',
    mood: 'intense',
    bpm: 143,
    duration_sec: 201.46,
    preview_url: '/api/assets/bgm/edm',
  },
  {
    id: 'phonk_drift',
    name: '暗黑漂移 · Phonk Drift',
    genre: 'phonk',
    mood: 'aggressive',
    bpm: 140,
    duration_sec: 34.29,
    preview_url: '/api/assets/bgm/phonk_drift',
  },
  {
    id: 'tactical_focus',
    name: '战术推演 · Tactical Focus',
    genre: 'esports_ambient',
    mood: 'tactical',
    bpm: 116,
    duration_sec: 37.24,
    preview_url: '/api/assets/bgm/tactical_focus',
  },
];

describe('BgmPicker & BgmPickerModal', () => {
  afterEach(() => {
    MockAudio.instances = [];
    vi.unstubAllGlobals();
  });

  it('AC-1 & AC-2: renders compact summary card (no inline track list), localized metadata without duplicate BPM, quick mode switcher, and synced hidden select', async () => {
    const user = userEvent.setup();
    seedBgmCatalog(RICH_CATALOG);
    const onChange = vi.fn();

    const { rerender } = render(
      <BgmPicker value="" defaultBgm="epic" onChange={onChange} />,
    );

    // Default state must NOT render inline track rows or modal
    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();
    expect(document.querySelector('[data-bgm-row="edm"]')).toBeNull();

    // Summary card shows localized metadata without raw snake_case or duplicate BPM
    const summary = screen.getByTestId('bgm-summary-card');
    expect(summary).toHaveTextContent('史诗战鼓 · Battle Theme A');
    expect(summary).toHaveTextContent('史诗交响 · 146 BPM · 1:36');
    expect(summary.textContent).not.toContain('orchestral_epic');
    expect((summary.textContent?.match(/146 BPM/g) || []).length).toBe(1);

    // Header trigger shows count
    expect(screen.getByTestId('open-bgm-picker')).toHaveTextContent('切换配乐 (4)');

    // Quick mode switch to 'none' works without opening modal
    await user.click(screen.getByTestId('bgm-quick-none'));
    expect(onChange).toHaveBeenCalledWith('none');
    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();

    // Hidden select stays synced including fallback option for unknown custom ID
    rerender(<BgmPicker value="legacy_removed_track" defaultBgm="epic" onChange={onChange} />);
    const select = document.getElementById('bgm') as HTMLSelectElement;
    expect(select.value).toBe('legacy_removed_track');
    expect(screen.getByTestId('bgm-summary-card')).toHaveTextContent('legacy_removed_track');

    // Quick switch back to auto
    await user.click(screen.getByTestId('bgm-quick-auto'));
    expect(onChange).toHaveBeenLastCalledWith('');
  });

  it('AC-1 edge cases: hides (0) when catalog is empty and hides preview button when template has no default BGM', async () => {
    const user = userEvent.setup();
    seedBgmCatalog([]);
    render(<BgmPicker value="" defaultBgm="" onChange={vi.fn()} />);

    const trigger = screen.getByTestId('open-bgm-picker');
    expect(trigger).toHaveTextContent('切换配乐');
    expect(trigger.textContent).not.toContain('(0)');
    expect(screen.queryByRole('button', { name: /试听/ })).not.toBeInTheDocument();

    await user.click(trigger);
    const modal = screen.getByTestId('bgm-picker-modal');
    expect(modal).toHaveTextContent('曲库加载中或暂无可选配乐');
    expect(within(modal).queryByRole('button', { name: '试听 跟随模板' })).not.toBeInTheDocument();
  });

  it('AC-3: renders modal in document.body portal, filters by coarse category, hides search <=12 tracks, shows search >12 tracks, and keeps preview decoupled from select', async () => {
    const user = userEvent.setup();
    vi.stubGlobal('Audio', MockAudio);
    seedBgmCatalog(RICH_CATALOG);
    const onChange = vi.fn();

    render(<BgmPicker value="" defaultBgm="epic" onChange={onChange} />);

    await user.click(screen.getByTestId('open-bgm-picker'));
    const modal = screen.getByTestId('bgm-picker-modal');
    // Portal renders directly inside document.body
    expect(modal.parentElement).toBe(document.body);
    // <= 12 tracks hides search input
    expect(screen.queryByTestId('bgm-search-input')).not.toBeInTheDocument();

    // Category filter works
    await user.click(within(modal).getByRole('tab', { name: /暗黑赛博/ }));
    expect(document.querySelector('[data-bgm-row="phonk_drift"]')).not.toBeNull();
    expect(document.querySelector('[data-bgm-row="edm"]')).toBeNull();

    // Clicking track row body previews without closing modal or calling onChange
    await user.click(within(modal).getByRole('button', { name: '试听 暗黑漂移 · Phonk Drift' }));
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByTestId('bgm-picker-modal')).toBeInTheDocument();
    expect(screen.getByTestId('bgm-mini-player')).toHaveTextContent('暗黑漂移 · Phonk Drift');
    expect(MockAudio.instances).toHaveLength(1);
    expect(MockAudio.instances[0].src).toBe('/api/assets/bgm/phonk_drift');

    // Clicking "选用" commits selection and closes modal
    await user.click(within(modal).getByRole('button', { name: '选用 暗黑漂移 · Phonk Drift' }));
    expect(onChange).toHaveBeenCalledWith('phonk_drift');
    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();
  });

  it('AC-3 progressive search: shows search box when catalog has >12 tracks and supports mini-player "使用这首" CTA', async () => {
    const user = userEvent.setup();
    vi.stubGlobal('Audio', MockAudio);
    const bigCatalog: BgmCatalogItem[] = Array.from({ length: 13 }, (_, idx) => ({
      id: `track_${idx + 1}`,
      name: idx === 12 ? '银河终章 · Galaxy Finale' : `曲目 ${idx + 1}`,
      genre: idx % 2 === 0 ? 'orchestral_epic' : 'synthwave',
      mood: idx % 2 === 0 ? 'epic' : 'cyber',
      bpm: 120 + idx,
      duration_sec: 45,
      preview_url: `/api/assets/bgm/track_${idx + 1}`,
    }));
    seedBgmCatalog(bigCatalog);
    const onChange = vi.fn();

    render(<BgmPicker value="" defaultBgm="track_1" onChange={onChange} />);
    await user.click(screen.getByTestId('open-bgm-picker'));

    const search = screen.getByTestId('bgm-search-input');
    await user.type(search, '银河');
    expect(document.querySelector('[data-bgm-row="track_13"]')).not.toBeNull();
    expect(document.querySelector('[data-bgm-row="track_2"]')).toBeNull();

    // Preview track_13 then adopt via mini-player button
    await user.click(screen.getByRole('button', { name: '试听 银河终章 · Galaxy Finale' }));
    const useBtn = screen.getByTestId('bgm-mini-use-track');
    await user.click(useBtn);

    expect(onChange).toHaveBeenCalledWith('track_13');
    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();
  });

  it('AC-4: shares single Audio across sidebar and modal, preserves selected track audio on close, stops unselected track audio on Esc/close, and restores focus', async () => {
    const user = userEvent.setup();
    vi.stubGlobal('Audio', MockAudio);
    seedBgmCatalog(RICH_CATALOG);

    render(<BgmPicker value="" defaultBgm="epic" onChange={vi.fn()} />);

    // 1. Start previewing in sidebar summary card
    await user.click(screen.getByRole('button', { name: '试听 跟随模板' }));
    expect(MockAudio.instances).toHaveLength(1);
    expect(screen.getByTestId('bgm-summary-card')).toHaveAttribute('data-playing', 'true');

    // 2. Open modal -> synced playing state without creating a second Audio
    const trigger = screen.getByTestId('open-bgm-picker');
    await user.click(trigger);
    expect(MockAudio.instances).toHaveLength(1);
    expect(document.querySelector('[data-bgm-row="auto"]')).toHaveAttribute('data-playing', 'true');
    expect(document.querySelector('[data-bgm-row="epic"]')).toHaveAttribute('data-playing', 'false');

    // 3. Close modal while playing selected track -> audio keeps playing seamlessly
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();
    expect(MockAudio.instances[0].pause).not.toHaveBeenCalled();
    expect(screen.getByTestId('bgm-summary-card')).toHaveAttribute('data-playing', 'true');

    // 4. Re-open modal, preview unselected track 'edm', then close via Esc -> audio stops immediately
    await user.click(trigger);
    await user.click(screen.getByRole('button', { name: '试听 疾速电音 · Black Diamond' }));
    expect(MockAudio.instances).toHaveLength(2);

    // Focus inside modal so focus restoration triggers
    const closeBtn = screen.getByRole('button', { name: '关闭背景音乐弹窗' });
    closeBtn.focus();
    fireEvent.keyDown(window, { key: 'Escape' });

    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();
    expect(MockAudio.instances[1].pause).toHaveBeenCalled();
    expect(screen.getByTestId('bgm-summary-card')).toHaveAttribute('data-playing', 'false');
    expect(document.activeElement).toBe(trigger);
  });

  it('AC-4: supports controlled pickerOpen prop and seek bar interaction in mini player', async () => {
    const user = userEvent.setup();
    vi.stubGlobal('Audio', MockAudio);
    seedBgmCatalog(RICH_CATALOG);
    const onPickerOpenChange = vi.fn();

    render(
      <BgmPicker
        value=""
        defaultBgm="epic"
        onChange={vi.fn()}
        pickerOpen={true}
        onPickerOpenChange={onPickerOpenChange}
      />,
    );

    expect(screen.getByTestId('bgm-picker-modal')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '试听 疾速电音 · Black Diamond' }));

    const audio = MockAudio.instances[0];
    act(() => {
      audio.duration = 200;
      audio.onloadedmetadata?.();
    });

    const slider = screen.getByTestId('bgm-mini-seek') as HTMLInputElement;
    expect(slider.disabled).toBe(false);
    fireEvent.change(slider, { target: { value: '50' } });
    expect(audio.currentTime).toBeCloseTo(100, 3);

    await user.click(screen.getByRole('button', { name: '关闭背景音乐弹窗' }));
    expect(onPickerOpenChange).toHaveBeenCalledWith(false);
  });

  it('AC-4: controlled external close (pickerOpen true -> false) stops unselected preview audio and preserves/normalizes template default track', async () => {
    const user = userEvent.setup();
    vi.stubGlobal('Audio', MockAudio);
    seedBgmCatalog(RICH_CATALOG);
    const onPickerOpenChange = vi.fn();

    // Case 1: Preview unselected track 'edm', then parent externally sets pickerOpen=false -> audio must stop
    const { rerender } = render(
      <BgmPicker
        value=""
        defaultBgm="epic"
        onChange={vi.fn()}
        pickerOpen={true}
        onPickerOpenChange={onPickerOpenChange}
      />,
    );

    await user.click(screen.getByRole('button', { name: '试听 疾速电音 · Black Diamond' }));
    expect(MockAudio.instances).toHaveLength(1);
    expect(MockAudio.instances[0].pause).not.toHaveBeenCalled();

    rerender(
      <BgmPicker
        value=""
        defaultBgm="epic"
        onChange={vi.fn()}
        pickerOpen={false}
        onPickerOpenChange={onPickerOpenChange}
      />,
    );

    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();
    expect(MockAudio.instances[0].pause).toHaveBeenCalled();
    expect(screen.getByTestId('bgm-summary-card')).toHaveAttribute('data-playing', 'false');

    // Case 2: Re-open, preview template default track 'epic' from track list, then external close -> keeps playing & normalizes to auto
    rerender(
      <BgmPicker
        value=""
        defaultBgm="epic"
        onChange={vi.fn()}
        pickerOpen={true}
        onPickerOpenChange={onPickerOpenChange}
      />,
    );

    await user.click(screen.getByRole('button', { name: '试听 史诗战鼓 · Battle Theme A' }));
    expect(document.querySelector('[data-bgm-row="auto"]')).toHaveAttribute('data-playing', 'false');
    expect(document.querySelector('[data-bgm-row="epic"]')).toHaveAttribute('data-playing', 'true');

    rerender(
      <BgmPicker
        value=""
        defaultBgm="epic"
        onChange={vi.fn()}
        pickerOpen={false}
        onPickerOpenChange={onPickerOpenChange}
      />,
    );

    expect(MockAudio.instances[1].pause).not.toHaveBeenCalled();
    expect(screen.getByTestId('bgm-summary-card')).toHaveAttribute('data-playing', 'true');

    // Re-open -> rowKey normalized to __auto__ without double highlight
    rerender(
      <BgmPicker
        value=""
        defaultBgm="epic"
        onChange={vi.fn()}
        pickerOpen={true}
        onPickerOpenChange={onPickerOpenChange}
      />,
    );
    expect(document.querySelector('[data-bgm-row="auto"]')).toHaveAttribute('data-playing', 'true');
    expect(document.querySelector('[data-bgm-row="epic"]')).toHaveAttribute('data-playing', 'false');
  });

  it('AC-4: handles invalid duration (0/NaN/Infinity), full pointer drag lifecycle, and resets scrubbing on modal close mid-drag', async () => {
    const user = userEvent.setup();
    vi.stubGlobal('Audio', MockAudio);
    seedBgmCatalog(RICH_CATALOG);

    render(<BgmPicker value="" defaultBgm="epic" onChange={vi.fn()} />);

    await user.click(screen.getByTestId('open-bgm-picker'));
    await user.click(screen.getByRole('button', { name: '试听 史诗战鼓 · Battle Theme A' }));
    const audio = MockAudio.instances[0];

    // Before valid duration (0 / NaN / Infinity), slider is disabled
    for (const badDuration of [0, Number.NaN, Number.POSITIVE_INFINITY]) {
      act(() => {
        audio.duration = badDuration;
        audio.onloadedmetadata?.();
      });
      const slider = screen.getByTestId('bgm-mini-seek') as HTMLInputElement;
      expect(slider.disabled).toBe(true);
    }

    // Valid duration enables slider; pointerDown -> change -> window pointerUp commits seek
    act(() => {
      audio.duration = 100;
      audio.onloadedmetadata?.();
    });
    const slider = screen.getByTestId('bgm-mini-seek') as HTMLInputElement;
    expect(slider.disabled).toBe(false);

    fireEvent.pointerDown(slider);
    fireEvent.change(slider, { target: { value: '40' } });
    // While dragging, ontimeupdate must not clobber preview position
    act(() => {
      audio.currentTime = 10;
      audio.ontimeupdate?.();
    });
    expect(slider.value).toBe('40');

    // Release outside element via window pointerup
    fireEvent.pointerUp(window);
    expect(audio.currentTime).toBeCloseTo(40, 3);

    // Start dragging again, then close modal mid-drag via Esc (selected track keeps playing)
    fireEvent.pointerDown(slider);
    fireEvent.change(slider, { target: { value: '75' } });
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByTestId('bgm-picker-modal')).not.toBeInTheDocument();

    // Scrubbing must have been cleared on close, so ontimeupdate continues updating progress
    act(() => {
      audio.currentTime = 60;
      audio.ontimeupdate?.();
    });
    const summaryBar = screen
      .getByTestId('bgm-summary-card')
      .querySelector('[style*="width"]') as HTMLElement | null;
    expect(summaryBar).not.toBeNull();
    expect(summaryBar?.style.width).toBe('60%');
  });

  it('AC-1 & AC-3 & AC-4: modal follow-template preview does not select/close, defaultBgm="none" hides preview buttons, and Esc is ignored when closed', async () => {
    const user = userEvent.setup();
    vi.stubGlobal('Audio', MockAudio);
    seedBgmCatalog(RICH_CATALOG);
    const onChange = vi.fn();
    const onPickerOpenChange = vi.fn();

    const { rerender } = render(
      <BgmPicker
        value="edm"
        defaultBgm="epic"
        onChange={onChange}
        pickerOpen={false}
        onPickerOpenChange={onPickerOpenChange}
      />,
    );

    // Esc while closed must not invoke onPickerOpenChange
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onPickerOpenChange).not.toHaveBeenCalled();

    // Open modal and click independent preview button inside "跟随模板" card -> previews without selecting or closing
    rerender(
      <BgmPicker
        value="edm"
        defaultBgm="epic"
        onChange={onChange}
        pickerOpen={true}
        onPickerOpenChange={onPickerOpenChange}
      />,
    );
    await user.click(screen.getByRole('button', { name: '试听 跟随模板' }));
    expect(onChange).not.toHaveBeenCalled();
    expect(onPickerOpenChange).not.toHaveBeenCalled();
    expect(screen.getByTestId('bgm-picker-modal')).toBeInTheDocument();
    expect(document.querySelector('[data-bgm-row="auto"]')).toHaveAttribute('data-playing', 'true');

    // defaultBgm="none" hides preview button on both sidebar and modal follow-template card
    rerender(
      <BgmPicker
        value=""
        defaultBgm="none"
        onChange={onChange}
        pickerOpen={true}
        onPickerOpenChange={onPickerOpenChange}
      />,
    );
    expect(screen.queryByRole('button', { name: /试听 跟随模板/ })).not.toBeInTheDocument();
    const summary = screen.getByTestId('bgm-summary-card');
    expect(within(summary).queryByRole('button', { name: /试听/ })).not.toBeInTheDocument();
  });
});
