import type {
  AnalyticsEventInput,
  AnalyticsEventsResponse,
  AnalyticsSource,
} from '../types/api';
import { STORAGE_KEYS } from './config';
import { request } from './request';
import { getDefaultAdapter, type WxAdapter } from './wx_adapter';

export const MAX_ANALYTICS_BATCH_SIZE = 20;

function randomSegment(): string {
  return Math.random().toString(36).slice(2, 10);
}

export function getOrCreateSessionKey(adapter: WxAdapter = getDefaultAdapter()): string {
  const existing = adapter.getStorageSync(STORAGE_KEYS.SESSION_KEY).trim();
  if (existing && existing.length <= 64) {
    return existing;
  }
  const generated = `mp_${Date.now().toString(36)}_${randomSegment()}`.slice(0, 64);
  adapter.setStorageSync(STORAGE_KEYS.SESSION_KEY, generated);
  return generated;
}

export interface AnalyticsTrackerOptions {
  defaultSource?: AnalyticsSource;
  maxBatchSize?: number;
  autoFlush?: boolean;
}

export class AnalyticsTracker {
  private readonly adapter: WxAdapter;
  private readonly defaultSource: AnalyticsSource;
  private readonly maxBatchSize: number;
  private readonly autoFlush: boolean;
  private queue: AnalyticsEventInput[] = [];
  private flushing: Promise<boolean> | null = null;

  constructor(
    adapter: WxAdapter = getDefaultAdapter(),
    options: AnalyticsTrackerOptions = {},
  ) {
    this.adapter = adapter;
    this.defaultSource = options.defaultSource || 'miniprogram';
    this.maxBatchSize = Math.min(
      MAX_ANALYTICS_BATCH_SIZE,
      Math.max(1, options.maxBatchSize ?? MAX_ANALYTICS_BATCH_SIZE),
    );
    this.autoFlush = options.autoFlush ?? false;
  }

  enqueue(event: AnalyticsEventInput): void {
    const normalized: AnalyticsEventInput = {
      ...event,
      session_key: (event.session_key || getOrCreateSessionKey(this.adapter)).slice(0, 64),
      source: event.source || this.defaultSource,
    };
    this.queue.push(normalized);

    if (this.autoFlush || this.queue.length >= this.maxBatchSize) {
      void this.flush();
    }
  }

  getQueueSize(): number {
    return this.queue.length;
  }

  async flush(): Promise<boolean> {
    if (this.queue.length === 0) return true;
    if (this.flushing) {
      await this.flushing;
      if (this.queue.length === 0) return true;
    }

    const run = async (): Promise<boolean> => {
      let allSucceeded = true;
      while (this.queue.length > 0) {
        const batch = this.queue.splice(0, this.maxBatchSize);
        try {
          await request<AnalyticsEventsResponse>(
            '/api/analytics/events',
            {
              method: 'POST',
              data: { events: batch },
              timeout: 5000,
            },
            this.adapter,
          );
        } catch {
          // Non-blocking best-effort telemetry: swallow errors so UI is never disrupted.
          allSucceeded = false;
        }
      }
      return allSucceeded;
    };

    this.flushing = run();
    try {
      return await this.flushing;
    } finally {
      this.flushing = null;
    }
  }

  clear(): void {
    this.queue = [];
  }
}

let defaultTracker: AnalyticsTracker | null = null;

function getDefaultTracker(): AnalyticsTracker {
  if (!defaultTracker) {
    defaultTracker = new AnalyticsTracker(getDefaultAdapter(), {
      defaultSource: 'miniprogram',
      autoFlush: true,
    });
  }
  return defaultTracker;
}

export function trackEvent(
  event: AnalyticsEventInput,
  adapter?: WxAdapter,
): Promise<boolean> {
  if (adapter) {
    const tracker = new AnalyticsTracker(adapter, {
      defaultSource: 'miniprogram',
      autoFlush: false,
    });
    tracker.enqueue(event);
    return tracker.flush();
  }
  const tracker = getDefaultTracker();
  tracker.enqueue(event);
  return tracker.flush();
}

export function resetDefaultAnalyticsTracker(): void {
  defaultTracker = null;
}
