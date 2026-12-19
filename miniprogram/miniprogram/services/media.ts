import { DM_SOURCE_HEADER, DM_SOURCE_VALUE, STORAGE_KEYS, getApiBaseUrl, normalizeBaseUrl } from './config';
import { getDefaultAdapter, type WxAdapter } from './wx_adapter';

const SHARE_TOKEN_QUERY_RE = /[?&](share_token|t)=/;

export function isExternalURL(url: string): boolean {
  return url.startsWith('http://') || url.startsWith('https://');
}

/**
 * Aligned with frontend/src/utils/format.ts & backend decorateJobMediaURLs:
 * - Never rewrite external http(s):// CDN URLs.
 * - Only append share_token to control-plane relative paths (/api/jobs/...).
 * - Never duplicate if ?share_token= or ?t= (or &) is already present.
 */
export function appendShareTokenToMediaURL(url: string, shareToken?: string): string {
  if (!url || !shareToken) return url;
  if (isExternalURL(url)) return url;
  if (!url.startsWith('/api/jobs/')) return url;
  if (SHARE_TOKEN_QUERY_RE.test(url)) return url;
  const sep = url.includes('?') ? '&' : '?';
  return `${url}${sep}share_token=${encodeURIComponent(shareToken.trim())}`;
}

export function resolveMediaURL(
  rawUrl?: string,
  shareToken?: string,
  apiBaseUrl?: string,
  adapter: WxAdapter = getDefaultAdapter(),
): string {
  if (!rawUrl) return '';
  const trimmed = rawUrl.trim();
  if (!trimmed) return '';
  if (isExternalURL(trimmed)) {
    return trimmed;
  }
  const withToken = appendShareTokenToMediaURL(trimmed, shareToken);
  const base = apiBaseUrl ? normalizeBaseUrl(apiBaseUrl) : getApiBaseUrl(adapter);
  const normalizedPath = withToken.startsWith('/') ? withToken : `/${withToken}`;
  return `${base}${normalizedPath}`;
}

export function isPhotoAlbumAuthDenied(err: unknown): boolean {
  const msg =
    err instanceof Error
      ? err.message
      : typeof err === 'string'
        ? err
        : typeof err === 'object' && err !== null && 'errMsg' in err
          ? String((err as { errMsg?: unknown }).errMsg || '')
          : '';
  const lower = msg.toLowerCase();
  return (
    lower.includes('auth deny') ||
    lower.includes('auth denied') ||
    lower.includes('authorize') ||
    lower.includes('denied') ||
    lower.includes('permission')
  );
}

export interface SaveVideoOptions {
  videoUrl: string;
  shareToken?: string;
  apiBaseUrl?: string;
  timeout?: number;
}

export interface SaveVideoResult {
  saved: boolean;
  cancelled?: boolean;
  permissionDenied?: boolean;
  retriedAfterSetting?: boolean;
  filePath?: string;
  downloadUrl: string;
}

export async function saveVideoToAlbum(
  options: SaveVideoOptions,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<SaveVideoResult> {
  const rawUrl = (options.videoUrl || '').trim();
  if (!rawUrl) {
    throw new Error('视频地址为空，暂无法保存');
  }

  const downloadUrl = resolveMediaURL(rawUrl, options.shareToken, options.apiBaseUrl, adapter);
  const header: Record<string, string> = {};

  // Only send Bearer token & X-DM-Source to our control-plane API, never leak token to external CDN.
  if (!isExternalURL(rawUrl)) {
    header[DM_SOURCE_HEADER] = DM_SOURCE_VALUE;
    const token = adapter.getStorageSync(STORAGE_KEYS.TOKEN).trim();
    if (token) {
      header.Authorization = `Bearer ${token}`;
    }
  }

  const downloaded = await adapter.downloadFile({
    url: downloadUrl,
    header: Object.keys(header).length > 0 ? header : undefined,
    timeout: options.timeout ?? 60000,
  });

  if (downloaded.statusCode < 200 || downloaded.statusCode >= 300 || !downloaded.tempFilePath) {
    throw new Error(`视频下载失败（HTTP ${downloaded.statusCode}）`);
  }

  try {
    await adapter.saveVideoToPhotosAlbum(downloaded.tempFilePath);
    return {
      saved: true,
      filePath: downloaded.tempFilePath,
      downloadUrl,
    };
  } catch (err) {
    if (!isPhotoAlbumAuthDenied(err)) {
      throw err;
    }

    const modal = await adapter.showModal({
      title: '需要相册权限',
      content: '请开启「保存到相册」权限，以便将 Dota 2 高光视频保存到手机相册。',
      confirmText: '去开启',
      cancelText: '暂不保存',
      showCancel: true,
    });

    if (!modal.confirm) {
      return {
        saved: false,
        cancelled: true,
        permissionDenied: true,
        downloadUrl,
      };
    }

    const setting = await adapter.openSetting();
    if (setting.authSetting['scope.writePhotosAlbum'] === true) {
      await adapter.saveVideoToPhotosAlbum(downloaded.tempFilePath);
      return {
        saved: true,
        retriedAfterSetting: true,
        filePath: downloaded.tempFilePath,
        downloadUrl,
      };
    }

    return {
      saved: false,
      cancelled: false,
      permissionDenied: true,
      downloadUrl,
    };
  }
}
