import { useEffect, useState } from 'react';
import { apiRequest } from '../api/client';
import { listTemplates } from '../api/jobs';
import type { BgmCatalogItem, BgmCatalogResponse, TemplatesResponse } from '../types/api';

let cachedBgmItems: BgmCatalogItem[] | null = null;
let inflightBgm: Promise<BgmCatalogItem[]> | null = null;
const bgmListeners = new Set<() => void>();

function notifyBgmListeners(): void {
  for (const fn of bgmListeners) {
    try {
      fn();
    } catch {
      // ignore
    }
  }
}

export async function fetchTemplatesCatalog(): Promise<TemplatesResponse> {
  return listTemplates();
}

export async function fetchBgmCatalog(force = false): Promise<BgmCatalogItem[]> {
  if (!force && cachedBgmItems !== null) {
    return cachedBgmItems;
  }
  if (!force && inflightBgm) {
    return inflightBgm;
  }
  const req = apiRequest<BgmCatalogResponse>('/api/assets/bgm')
    .then((res) => {
      const items = Array.isArray(res?.items) ? res.items : [];
      cachedBgmItems = items;
      notifyBgmListeners();
      return items;
    })
    .catch(() => cachedBgmItems ?? [])
    .finally(() => {
      inflightBgm = null;
    });
  inflightBgm = req;
  return req;
}

export function getBgmCatalog(): BgmCatalogItem[] {
  return cachedBgmItems ?? [];
}

export function seedBgmCatalog(items: BgmCatalogItem[]): void {
  cachedBgmItems = [...items];
  notifyBgmListeners();
}

export function resetTemplateServicesForTest(): void {
  cachedBgmItems = null;
  inflightBgm = null;
  notifyBgmListeners();
}

export function useBgmCatalog(): BgmCatalogItem[] {
  const [items, setItems] = useState<BgmCatalogItem[]>(() => getBgmCatalog());

  useEffect(() => {
    const onUpdate = () => setItems(getBgmCatalog());
    bgmListeners.add(onUpdate);
    if (cachedBgmItems === null) {
      void fetchBgmCatalog();
    }
    return () => {
      bgmListeners.delete(onUpdate);
    };
  }, []);

  return items;
}

export function formatBgmLabel(bgmId?: string | null, items?: BgmCatalogItem[]): string {
  const clean = String(bgmId || '').trim();
  if (!clean) return '跟随模板';
  if (clean === 'none') return '纯游戏原声';
  const list = items && items.length > 0 ? items : getBgmCatalog();
  const found = list.find((item) => item.id === clean);
  return found?.name || clean;
}
