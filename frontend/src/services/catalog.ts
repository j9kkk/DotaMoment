import { useEffect, useState } from 'react';
import type {
  CatalogGameMode,
  CatalogHero,
  CatalogKeyEventType,
  CatalogLobbyType,
  CatalogPayload,
  CatalogScene,
  CatalogTag,
} from '../types/catalog.gen';

const CATALOG_STORAGE_KEY = 'dotamoment.catalog.v2';

interface CatalogIndex {
  payload: CatalogPayload;
  heroBySlug: Map<string, CatalogHero>;
  heroById: Map<number, CatalogHero>;
  slugByCn: Map<string, string>;
  heroAliases: Map<string, string>;
  sceneByType: Map<string, CatalogScene>;
  sceneLabelCn: Map<string, string>;
  tagById: Map<string, CatalogTag>;
  keyEventById: Map<string, CatalogKeyEventType>;
  gameModeById: Map<number, CatalogGameMode>;
  lobbyTypeById: Map<number, CatalogLobbyType>;
}

interface PersistedCatalog {
  etag: string;
  payload: CatalogPayload;
}

type CatalogListener = () => void;

let currentIndex: CatalogIndex | null = null;
let currentEtag = '';
let inflightLoad: Promise<CatalogPayload | null> | null = null;
const listeners = new Set<CatalogListener>();

function normalizeKey(raw?: string): string {
  return String(raw || '')
    .trim()
    .toLowerCase()
    .replace(/[\s-]+/g, '_');
}

function buildIndex(payload: CatalogPayload): CatalogIndex {
  const heroBySlug = new Map<string, CatalogHero>();
  const heroById = new Map<number, CatalogHero>();
  const slugByCn = new Map<string, string>();
  const heroAliases = new Map<string, string>();

  for (const hero of payload.heroes || []) {
    const slug = normalizeKey(hero.slug);
    if (!slug) continue;
    heroBySlug.set(slug, hero);
    if (typeof hero.id === 'number' && hero.id > 0) {
      heroById.set(hero.id, hero);
    }
    if (hero.cn && hero.cn.trim()) {
      slugByCn.set(hero.cn.trim(), slug);
    }
    for (const alias of hero.aliases || []) {
      const a = normalizeKey(alias);
      if (a) heroAliases.set(a, slug);
    }
  }
  for (const [alias, target] of Object.entries(payload.hero_aliases || {})) {
    const a = normalizeKey(alias);
    const t = normalizeKey(target);
    if (a && t) heroAliases.set(a, t);
  }

  const sceneByType = new Map<string, CatalogScene>();
  const sceneLabelCn = new Map<string, string>();
  for (const sc of payload.scenes || []) {
    const t = normalizeKey(sc.type);
    if (!t) continue;
    sceneByType.set(t, sc);
    if (sc.label_cn && sc.label_cn.trim()) {
      sceneLabelCn.set(t, sc.label_cn.trim());
      const normLabel = normalizeKey(sc.label);
      if (normLabel) {
        sceneLabelCn.set(normLabel, sc.label_cn.trim());
      }
    }
  }
  for (const [alias, cn] of Object.entries(payload.scene_label_aliases || {})) {
    const k = normalizeKey(alias);
    const v = String(cn || '').trim();
    if (k && v) {
      sceneLabelCn.set(k, v);
    }
  }

  const tagById = new Map<string, CatalogTag>();
  for (const tag of payload.tags || []) {
    const k = normalizeKey(tag.id);
    if (k) tagById.set(k, tag);
  }

  const keyEventById = new Map<string, CatalogKeyEventType>();
  for (const ev of payload.key_event_types || []) {
    const k = normalizeKey(ev.id);
    if (k) keyEventById.set(k, ev);
  }

  const gameModeById = new Map<number, CatalogGameMode>();
  for (const gm of payload.game_modes || []) {
    if (typeof gm.id === 'number') {
      gameModeById.set(gm.id, gm);
    }
  }

  const lobbyTypeById = new Map<number, CatalogLobbyType>();
  for (const lt of payload.lobby_types || []) {
    if (typeof lt.id === 'number') {
      lobbyTypeById.set(lt.id, lt);
    }
  }

  return {
    payload,
    heroBySlug,
    heroById,
    slugByCn,
    heroAliases,
    sceneByType,
    sceneLabelCn,
    tagById,
    keyEventById,
    gameModeById,
    lobbyTypeById,
  };
}

function notifyListeners(): void {
  for (const fn of listeners) {
    try {
      fn();
    } catch {
      // ignore listener error
    }
  }
}

function readPersistedCatalog(): PersistedCatalog | null {
  if (typeof window === 'undefined') return null;
  try {
    const raw = window.localStorage.getItem(CATALOG_STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<PersistedCatalog>;
    if (parsed && parsed.payload && Array.isArray(parsed.payload.heroes)) {
      return {
        etag: typeof parsed.etag === 'string' ? parsed.etag : '',
        payload: parsed.payload,
      };
    }
  } catch {
    // ignore storage errors
  }
  return null;
}

function writePersistedCatalog(etag: string, payload: CatalogPayload): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.setItem(CATALOG_STORAGE_KEY, JSON.stringify({ etag, payload }));
  } catch {
    // ignore quota errors
  }
}

function hydrateFromStorageIfNeeded(): void {
  if (currentIndex) return;
  const cached = readPersistedCatalog();
  if (cached) {
    currentEtag = cached.etag;
    currentIndex = buildIndex(cached.payload);
  }
}

export function seedCatalog(payload: CatalogPayload, etag = ''): void {
  currentEtag = etag || (payload.catalog_hash ? `"${payload.catalog_hash}"` : '');
  currentIndex = buildIndex(payload);
  notifyListeners();
}

export function resetCatalogForTest(): void {
  currentIndex = null;
  currentEtag = '';
  inflightLoad = null;
  if (typeof window !== 'undefined') {
    try {
      window.localStorage.removeItem(CATALOG_STORAGE_KEY);
    } catch {
      // ignore
    }
  }
  notifyListeners();
}

export function getCatalog(): CatalogPayload | null {
  hydrateFromStorageIfNeeded();
  return currentIndex ? currentIndex.payload : null;
}

export function subscribeCatalog(listener: CatalogListener): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export async function loadCatalog(force = false): Promise<CatalogPayload | null> {
  hydrateFromStorageIfNeeded();
  if (!force && inflightLoad) {
    return inflightLoad;
  }
  const req = (async (): Promise<CatalogPayload | null> => {
    try {
      const headers = new Headers();
      if (!force && currentEtag) {
        headers.set('If-None-Match', currentEtag);
      }
      const resp = await fetch('/api/catalog', {
        credentials: 'include',
        headers,
      });
      if (resp.status === 304 && currentIndex) {
        return currentIndex.payload;
      }
      if (!resp.ok) {
        return currentIndex ? currentIndex.payload : null;
      }
      const data = (await resp.json()) as CatalogPayload;
      if (!data || !Array.isArray(data.heroes)) {
        return currentIndex ? currentIndex.payload : null;
      }
      const nextEtag = resp.headers.get('ETag') || (data.catalog_hash ? `"${data.catalog_hash}"` : '');
      currentEtag = nextEtag;
      currentIndex = buildIndex(data);
      writePersistedCatalog(nextEtag, data);
      notifyListeners();
      return data;
    } catch {
      return currentIndex ? currentIndex.payload : null;
    } finally {
      inflightLoad = null;
    }
  })();
  inflightLoad = req;
  return req;
}

export function useCatalog(): CatalogPayload | null {
  const [payload, setPayload] = useState<CatalogPayload | null>(() => getCatalog());

  useEffect(() => {
    const unsub = subscribeCatalog(() => {
      setPayload(getCatalog());
    });
    if (!getCatalog()) {
      void loadCatalog();
    }
    return unsub;
  }, []);

  return payload;
}

function getIndex(): CatalogIndex | null {
  hydrateFromStorageIfNeeded();
  return currentIndex;
}

export function resolveHeroSlugFromCatalog(params: {
  heroId?: number;
  heroName?: string;
  heroCn?: string;
  heroSlug?: string;
}): string {
  const idx = getIndex();
  const resolveToken = (raw?: string): string => {
    const cleaned = String(raw || '')
      .trim()
      .toLowerCase()
      .replace(/^npc_dota_hero_/, '')
      .replace(/^npc_dota_/, '')
      .replace(/[\s-]+/g, '_');
    if (!cleaned) return '';
    const mapped = idx?.heroAliases.get(cleaned) || cleaned;
    return /^[a-z0-9_]+$/.test(mapped) ? mapped : '';
  };

  if (params.heroSlug) {
    const s = resolveToken(params.heroSlug);
    if (s) return s;
  }
  if (params.heroName) {
    const s = resolveToken(params.heroName);
    if (s) return s;
  }
  if (typeof params.heroId === 'number' && idx?.heroById.has(params.heroId)) {
    return idx.heroById.get(params.heroId)!.slug;
  }
  if (params.heroCn && idx?.slugByCn.has(params.heroCn.trim())) {
    return idx.slugByCn.get(params.heroCn.trim())!;
  }
  return '';
}

export function heroCnFromCatalog(name?: string): string {
  const raw = String(name || '').trim();
  if (!raw) return '';
  const cleaned = raw
    .toLowerCase()
    .replace(/^npc_dota_hero_/, '')
    .replace(/^npc_dota_/, '')
    .replace(/[\s-]+/g, '_');
  const idx = getIndex();
  const slug = idx?.heroAliases.get(cleaned) || cleaned;
  const hero = idx?.heroBySlug.get(slug);
  if (hero?.cn) {
    return hero.cn;
  }
  return cleaned.replace(/_/g, ' ');
}

export function sceneLabelCnFromCatalog(type?: string, label?: string, labelCn?: string): string {
  const trimmedCn = String(labelCn || '').trim();
  if (trimmedCn) return trimmedCn;

  const idx = getIndex();
  const normType = normalizeKey(type);
  const trimmedLabel = String(label || '').trim();
  const normLabel = normalizeKey(trimmedLabel);

  if (normType === 'custom' && trimmedLabel && normLabel !== 'custom' && normLabel !== 'custom_clip') {
    const mapped = idx?.sceneLabelCn.get(normLabel);
    return mapped || trimmedLabel;
  }
  if (normType) {
    const mapped = idx?.sceneLabelCn.get(normType);
    if (mapped) return mapped;
  }
  if (normLabel) {
    const mapped = idx?.sceneLabelCn.get(normLabel);
    if (mapped) return mapped;
  }
  return trimmedLabel || String(type || '').trim() || '高光时刻';
}

export function sceneColorFromCatalog(type: string, checked: boolean): string {
  if (!checked) return 'rgba(255, 255, 255, 0.14)';
  const idx = getIndex();
  const sc = idx?.sceneByType.get(normalizeKey(type));
  return sc?.color || '#38bdf8';
}

export function tagLabelCnFromCatalog(tag: string, labelCn?: string): string | null {
  const key = normalizeKey(tag);
  if (!key) return null;
  const idx = getIndex();
  const entry = idx?.tagById.get(key);
  if (!entry || entry.noisy) return null;
  const cn = entry.label_cn.trim();
  if (!cn) return null;
  if (labelCn && cn === labelCn.trim()) return null;
  return cn;
}

export function tagColorClassFromCatalog(tagKey: string): string {
  const idx = getIndex();
  const entry = idx?.tagById.get(normalizeKey(tagKey));
  if (entry?.color_class) {
    return `pill ${entry.color_class}`;
  }
  return 'pill purple';
}

export function keyEventVerbCnFromCatalog(type?: string): string {
  const normType = normalizeKey(type);
  if (!normType) return '关键操作';
  const idx = getIndex();
  const direct = idx?.keyEventById.get(normType);
  if (direct?.verb_cn) return direct.verb_cn;
  if (normType === 'tp' || normType === 'teleport') {
    const tp = idx?.keyEventById.get('tp_arrival');
    if (tp?.verb_cn) return tp.verb_cn;
  }
  if (normType === 'spell_absorb') {
    const sr = idx?.keyEventById.get('spell_reflect');
    if (sr?.verb_cn) return sr.verb_cn;
  }
  return '关键操作';
}

export function matchBadgeLabelFromCatalog(
  gameMode?: number | null,
  lobbyType?: number | null,
): string | null {
  const idx = getIndex();
  if (typeof gameMode === 'number') {
    const mode = idx?.gameModeById.get(gameMode);
    if (mode?.is_turbo) return '快速';
  }
  if (typeof lobbyType === 'number') {
    const lobby = idx?.lobbyTypeById.get(lobbyType);
    if (lobby && lobby.code !== 'normal' && lobby.name_cn) {
      return lobby.name_cn;
    }
  }
  return null;
}

export function gameModeNameFromCatalog(gameMode: number, lobbyType?: number | null): string {
  const idx = getIndex();
  const mode = idx?.gameModeById.get(gameMode);
  const lobby = typeof lobbyType === 'number' ? idx?.lobbyTypeById.get(lobbyType) : undefined;
  if (mode?.is_turbo) {
    return mode.name_cn;
  }
  if (lobby?.name_cn && mode?.name_cn) {
    if (
      lobby.code === 'ranked' &&
      (mode.code === 'all_draft' || mode.code === 'all_pick_ranked' || mode.code === 'all_pick')
    ) {
      return `${lobby.name_cn}全选`;
    }
    if (
      lobby.code === 'normal' &&
      (mode.code === 'all_draft' || mode.code === 'all_pick_ranked' || mode.code === 'all_pick')
    ) {
      return '普通全选';
    }
    if (lobby.code === 'battle_cup' || lobby.code === 'tournament') {
      return mode.code === 'captains_mode' ? `${lobby.name_cn} · ${mode.name_cn}` : lobby.name_cn;
    }
    if (mode.name_cn.startsWith(lobby.name_cn)) {
      return mode.name_cn;
    }
    return `${lobby.name_cn}${mode.name_cn}`;
  }
  if (mode?.name_cn) return mode.name_cn;
  if (lobby?.name_cn) return lobby.name_cn;
  return gameMode > 0 ? `模式 #${gameMode}` : '';
}
