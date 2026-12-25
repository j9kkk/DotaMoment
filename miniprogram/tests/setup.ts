import fs from 'node:fs';
import path from 'node:path';
import { beforeEach } from 'vitest';
import {
  registerTemplateNames,
  resetCatalogForTest,
  seedCatalog,
  type MiniCatalogPayload,
} from '../miniprogram/services/catalog';

const CATALOG_PATH = path.resolve(__dirname, '../../renderer/catalog.json');
const TEMPLATES_PATH = path.resolve(__dirname, '../../renderer/resolved_templates.json');

const CATALOG_FIXTURE = JSON.parse(fs.readFileSync(CATALOG_PATH, 'utf-8')) as MiniCatalogPayload;
const TEMPLATES_FIXTURE = JSON.parse(fs.readFileSync(TEMPLATES_PATH, 'utf-8')) as {
  templates?: Array<{ id: string; name: string }>;
};

export function seedRuntimeMetadataForModule(mod: {
  seedCatalog: (payload: MiniCatalogPayload, etag?: string) => void;
  registerTemplateNames: (templates: Array<{ id: string; name: string }>) => void;
}): void {
  mod.seedCatalog(CATALOG_FIXTURE);
  mod.registerTemplateNames(TEMPLATES_FIXTURE.templates || []);
}

beforeEach(() => {
  resetCatalogForTest();
  seedCatalog(CATALOG_FIXTURE);
  registerTemplateNames(TEMPLATES_FIXTURE.templates || []);
});
