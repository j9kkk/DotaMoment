import type { AnalyticsEventInput } from '../types/api';

export const SESSION_KEY_STORAGE_KEY = 'dm_session_key';

let volatileSessionKey = '';

function generateSessionKey(): string {
  try {
    if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
      return `sess_${crypto.randomUUID().replace(/-/g, '').slice(0, 24)}`;
    }
  } catch {
    // fallback to Math.random
  }
  const ts = Date.now().toString(36);
  const rand = Math.random().toString(36).slice(2, 12);
  const rand2 = Math.random().toString(36).slice(2, 8);
  return `sess_${ts}_${rand}${rand2}`.slice(0, 48);
}

/**
 * 读取或生成持久化匿名会话键（dm_session_key），用于漏斗独立去重统计。
 * 在 localStorage 不可用（无痕/配额满）时自动降级为内存级会话键。
 */
export function getSessionKey(): string {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      const stored = window.localStorage.getItem(SESSION_KEY_STORAGE_KEY);
      if (stored && stored.trim().length > 0 && stored.trim().length <= 64) {
        return stored.trim();
      }
      const next = generateSessionKey();
      window.localStorage.setItem(SESSION_KEY_STORAGE_KEY, next);
      return next;
    }
  } catch {
    // fallback to in-memory key when storage is blocked
  }

  if (!volatileSessionKey) {
    volatileSessionKey = generateSessionKey();
  }
  return volatileSessionKey;
}

/**
 * 非阻塞轻量事件上报（POST /api/analytics/events）。
 * 静默忽略任何网络或序列化异常，绝不阻塞页面交互或抛出未捕获异常。
 */
export function trackEvent(event: AnalyticsEventInput): void {
  if (!event || !event.event_name || typeof fetch !== 'function') {
    return;
  }

  try {
    const sessionKey = (event.session_key || getSessionKey()).trim().slice(0, 64);
    const item: Record<string, unknown> = {
      event_name: event.event_name.trim(),
      session_key: sessionKey,
      source: event.source || 'web',
    };
    if (event.template_id) {
      item.template_id = String(event.template_id).trim().slice(0, 64);
    }
    if (event.job_id) {
      item.job_id = String(event.job_id).trim().slice(0, 64);
    }
    if (event.meta && typeof event.meta === 'object') {
      item.meta = event.meta;
    }

    const body = JSON.stringify({ events: [item] });
    void fetch('/api/analytics/events', {
      method: 'POST',
      credentials: 'include',
      keepalive: true,
      headers: { 'Content-Type': 'application/json' },
      body,
    }).catch(() => {
      // swallow network errors silently
    });
  } catch {
    // swallow serialization or sync fetch errors silently
  }
}
