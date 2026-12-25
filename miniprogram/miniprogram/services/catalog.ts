import type { Template } from '../types/api';
import { ApiError, getHeader, requestWithMeta } from './request';
import { getDefaultAdapter, type WxAdapter } from './wx_adapter';

export interface MiniCatalogHero {
  id: number;
  slug: string;
  npc: string;
  cn: string;
  aliases?: string[];
}

export interface MiniCatalogScene {
  type: string;
  label: string;
  label_cn: string;
  color?: string;
}

export interface MiniCatalogGameMode {
  id: number;
  code: string;
  name_cn: string;
  is_turbo?: boolean;
}

export interface MiniCatalogLobbyType {
  id: number;
  code: string;
  name_cn: string;
}

export interface MiniCatalogPayload {
  schema_version: number;
  catalog_hash: string;
  heroes: MiniCatalogHero[];
  hero_aliases?: Record<string, string>;
  scenes: MiniCatalogScene[];
  scene_label_aliases?: Record<string, string>;
  game_modes: MiniCatalogGameMode[];
  lobby_types: MiniCatalogLobbyType[];
}

const CATALOG_STORAGE_KEY = 'dotamoment.mp.catalog.v2';
const TEMPLATE_NAMES_STORAGE_KEY = 'dotamoment.mp.template_names.v2';

interface CatalogIndex {
  payload: MiniCatalogPayload;
  sceneLabelCn: Map<string, string>;
  gameModeById: Map<number, MiniCatalogGameMode>;
  lobbyTypeById: Map<number, MiniCatalogLobbyType>;
  heroCnBySlug: Map<string, string>;
}

let currentIndex: CatalogIndex | null = null;
let currentEtag = '';
let inflightLoad: Promise<MiniCatalogPayload | null> | null = null;
const templateNameMap = new Map<string, string>();

function normalizeKey(raw?: string): string {
  return String(raw || '')
    .trim()
    .toLowerCase()
    .replace(/[\s-]+/g, '_');
}

function buildIndex(payload: MiniCatalogPayload): CatalogIndex {
  const sceneLabelCn = new Map<string, string>();
  for (const sc of payload.scenes || []) {
    const t = normalizeKey(sc.type);
    const cn = String(sc.label_cn || '').trim();
    if (!cn) continue;
    if (t) sceneLabelCn.set(t, cn);
    const l = normalizeKey(sc.label);
    if (l) sceneLabelCn.set(l, cn);
  }
  for (const [alias, cn] of Object.entries(payload.scene_label_aliases || {})) {
    const k = normalizeKey(alias);
    const v = String(cn || '').trim();
    if (k && v) sceneLabelCn.set(k, v);
  }

  const gameModeById = new Map<number, MiniCatalogGameMode>();
  for (const gm of payload.game_modes || []) {
    if (typeof gm.id === 'number') gameModeById.set(gm.id, gm);
  }

  const lobbyTypeById = new Map<number, MiniCatalogLobbyType>();
  for (const lt of payload.lobby_types || []) {
    if (typeof lt.id === 'number') lobbyTypeById.set(lt.id, lt);
  }

  const heroCnBySlug = new Map<string, string>();
  for (const hero of payload.heroes || []) {
    const slug = normalizeKey(hero.slug);
    if (slug && hero.cn) heroCnBySlug.set(slug, hero.cn.trim());
  }

  return { payload, sceneLabelCn, gameModeById, lobbyTypeById, heroCnBySlug };
}

function hydrateFromStorage(adapter: WxAdapter): void {
  if (currentIndex) return;
  try {
    const raw = adapter.getStorageSync(CATALOG_STORAGE_KEY);
    if (typeof raw !== 'string' || !raw) return;
    const parsed = JSON.parse(raw) as { etag?: string; payload?: MiniCatalogPayload };
    if (parsed?.payload && Array.isArray(parsed.payload.scenes)) {
      currentEtag = parsed.etag || '';
      currentIndex = buildIndex(parsed.payload);
    }
  } catch {
    // ignore storage errors
  }
}

export function seedCatalog(payload: MiniCatalogPayload, etag = ''): void {
  currentEtag = etag || (payload.catalog_hash ? `"${payload.catalog_hash}"` : '');
  currentIndex = buildIndex(payload);
}

export function resetCatalogForTest(): void {
  currentIndex = null;
  currentEtag = '';
  inflightLoad = null;
  templateNameMap.clear();
}

function safeDefaultAdapter(): WxAdapter | null {
  try {
    return getDefaultAdapter();
  } catch {
    return null;
  }
}

function getIndex(): CatalogIndex | null {
  if (!currentIndex) {
    const adapter = safeDefaultAdapter();
    if (adapter) {
      hydrateFromStorage(adapter);
    }
  }
  return currentIndex;
}

export function getCatalog(): MiniCatalogPayload | null {
  const idx = getIndex();
  return idx ? idx.payload : null;
}

export function registerTemplateNames(
  templates: Array<Pick<Template, 'id' | 'name'>>,
  adapter?: WxAdapter,
): void {
  let changed = false;
  for (const tpl of templates || []) {
    const id = String(tpl?.id || '').trim();
    const name = String(tpl?.name || '').trim();
    if (id && name) {
      if (templateNameMap.get(id) !== name) {
        templateNameMap.set(id, name);
        changed = true;
      }
    }
  }
  const targetAdapter = adapter ?? safeDefaultAdapter();
  if (changed && targetAdapter) {
    try {
      const obj: Record<string, string> = {};
      templateNameMap.forEach((v, k) => {
        obj[k] = v;
      });
      targetAdapter.setStorageSync(TEMPLATE_NAMES_STORAGE_KEY, JSON.stringify(obj));
    } catch {
      // ignore storage errors
    }
  }
}

export function hydrateTemplateNames(adapter: WxAdapter = getDefaultAdapter()): void {
  if (templateNameMap.size > 0) return;
  try {
    const raw = adapter.getStorageSync(TEMPLATE_NAMES_STORAGE_KEY);
    if (typeof raw !== 'string' || !raw) return;
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    if (parsed && typeof parsed === 'object') {
      for (const [k, v] of Object.entries(parsed)) {
        if (typeof v === 'string' && v.trim()) {
          templateNameMap.set(k.trim(), v.trim());
        }
      }
    }
  } catch {
    // ignore storage errors
  }
}

export function resolveTemplateName(templateId?: string): string {
  const clean = String(templateId || '').trim();
  if (!clean) return '';
  if (templateNameMap.size === 0) {
    try {
      hydrateTemplateNames();
    } catch {
      // ignore if wx adapter unavailable
    }
  }
  const hit = templateNameMap.get(clean);
  if (hit) return hit;
  if (clean.includes('9x16')) return `${clean} (9:16)`;
  if (clean.includes('16x9')) return `${clean} (16:9)`;
  return clean;
}

export async function loadCatalog(
  adapter: WxAdapter = getDefaultAdapter(),
  force = false,
): Promise<MiniCatalogPayload | null> {
  hydrateFromStorage(adapter);
  if (!force && inflightLoad) {
    return inflightLoad;
  }
  const headers: Record<string, string> = {};
  if (!force && currentEtag) {
    headers['If-None-Match'] = currentEtag;
  }
  const req = requestWithMeta<MiniCatalogPayload>('/api/catalog', { headers }, adapter)
    .then(({ data, headers: respHeaders }) => {
      if (data && Array.isArray(data.scenes)) {
        const nextEtag =
          getHeader(respHeaders, 'ETag') || (data.catalog_hash ? `"${data.catalog_hash}"` : '');
        currentEtag = nextEtag;
        currentIndex = buildIndex(data);
        try {
          adapter.setStorageSync(
            CATALOG_STORAGE_KEY,
            JSON.stringify({ etag: nextEtag, payload: data }),
          );
        } catch {
          // ignore storage quota errors
        }
      }
      return currentIndex ? currentIndex.payload : null;
    })
    .catch((err: unknown) => {
      if (err instanceof ApiError && err.status === 304) {
        return currentIndex ? currentIndex.payload : null;
      }
      return currentIndex ? currentIndex.payload : null;
    })
    .finally(() => {
      inflightLoad = null;
    });
  inflightLoad = req;
  return req;
}

export function clipLabelCNFromCatalog(type?: string, label?: string, labelCn?: string): string {
  const trimmedCn = String(labelCn || '').trim();
  if (trimmedCn) return trimmedCn;
  const idx = getIndex();
  const normType = normalizeKey(type);
  const trimmedLabel = String(label || '').trim();
  const normLabel = normalizeKey(trimmedLabel);

  if (normType === 'custom' && trimmedLabel && normLabel !== 'custom' && normLabel !== 'custom_clip') {
    const hit = idx?.sceneLabelCn.get(normLabel);
    return hit || trimmedLabel;
  }
  if (normType) {
    const hit = idx?.sceneLabelCn.get(normType);
    if (hit) return hit;
  }
  if (normLabel) {
    const hit = idx?.sceneLabelCn.get(normLabel);
    if (hit) return hit;
  }
  return trimmedLabel || String(type || '').trim() || '高光时刻';
}

export function gameModeTextFromCatalog(mode?: number, lobbyType?: number | null): string {
  if (mode === undefined || mode === null) return '常规对局';
  const idx = getIndex();
  const gm = idx?.gameModeById.get(mode);
  const lt = typeof lobbyType === 'number' ? idx?.lobbyTypeById.get(lobbyType) : undefined;
  if (gm?.is_turbo) return gm.name_cn;
  if (lt?.name_cn && gm?.name_cn) {
    if (
      lt.code === 'ranked' &&
      (gm.code === 'all_draft' || gm.code === 'all_pick_ranked' || gm.code === 'all_pick')
    ) {
      return `${lt.name_cn}全选`;
    }
    if (
      lt.code === 'normal' &&
      (gm.code === 'all_draft' || gm.code === 'all_pick_ranked' || gm.code === 'all_pick')
    ) {
      return '普通全选';
    }
    if (lt.code === 'battle_cup' || lt.code === 'tournament') {
      return gm.code === 'captains_mode' ? `${lt.name_cn} · ${gm.name_cn}` : lt.name_cn;
    }
    if (gm.name_cn.startsWith(lt.name_cn)) {
      return gm.name_cn;
    }
    return `${lt.name_cn}${gm.name_cn}`;
  }
  if (gm?.name_cn) return gm.name_cn;
  if (lt?.name_cn) return lt.name_cn;
  return `模式 #${mode}`;
}

export function heroCnFromCatalog(raw?: string): string {
  const cleaned = normalizeKey(String(raw || '').replace(/^npc_dota_hero_/, ''));
  if (!cleaned) return '';
  return getIndex()?.heroCnBySlug.get(cleaned) || '';
}
