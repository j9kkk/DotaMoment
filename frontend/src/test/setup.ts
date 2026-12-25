import '@testing-library/jest-dom/vitest';
import { cleanup } from '@testing-library/react';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { afterEach, beforeEach, vi } from 'vitest';
import { seedCatalog } from '../services/catalog';
import { seedBgmCatalog } from '../services/templates';
import type { CatalogPayload } from '../types/catalog.gen';

const catalogFixture = JSON.parse(
  readFileSync(resolve(__dirname, '../../../renderer/catalog.json'), 'utf-8'),
) as CatalogPayload;

const defaultTestBgm = [
  { id: 'epic', name: '史诗电竞', genre: 'orchestral', mood: 'epic', bpm: 128, preview_url: '/api/assets/bgm/epic' },
  { id: 'edm', name: '电音高燃', genre: 'electronic', mood: 'energetic', bpm: 132, preview_url: '/api/assets/bgm/edm' },
  { id: 'hype', name: '节奏卡点', genre: 'phonk', mood: 'aggressive', bpm: 138, preview_url: '/api/assets/bgm/hype' },
];

const memoryStorage = new Map<string, string>();
const fallbackStorage: Storage = {
  get length() {
    return memoryStorage.size;
  },
  clear() {
    memoryStorage.clear();
  },
  getItem(key: string) {
    return memoryStorage.has(key) ? memoryStorage.get(key)! : null;
  },
  key(index: number) {
    return Array.from(memoryStorage.keys())[index] ?? null;
  },
  removeItem(key: string) {
    memoryStorage.delete(key);
  },
  setItem(key: string, value: string) {
    memoryStorage.set(key, String(value));
  },
};

if (typeof window !== 'undefined' && typeof window.localStorage?.clear !== 'function') {
  Object.defineProperty(window, 'localStorage', {
    value: fallbackStorage,
    configurable: true,
  });
}

beforeEach(() => {
  seedCatalog(catalogFixture);
  seedBgmCatalog(defaultTestBgm);
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  window.localStorage?.clear?.();
});
