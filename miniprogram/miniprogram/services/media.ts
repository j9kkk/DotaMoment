import { DM_SOURCE_HEADER, DM_SOURCE_VALUE, STORAGE_KEYS, getApiBaseUrl, normalizeBaseUrl } from './config';
import { getDefaultAdapter, type WxAdapter, type WxDownloadOptions } from './wx_adapter';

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
  onProgress?: (progress: number) => void;
}

export interface SaveImageOptions {
  imageUrl: string;
  shareToken?: string;
  apiBaseUrl?: string;
  timeout?: number;
  onProgress?: (progress: number) => void;
}

export interface SaveVideoResult {
  saved: boolean;
  cancelled?: boolean;
  permissionDenied?: boolean;
  retriedAfterSetting?: boolean;
  filePath?: string;
  downloadUrl: string;
}

async function promptOpenAlbumSetting(
  adapter: WxAdapter,
  mediaLabel = 'Dota 2 高光视频',
): Promise<{ granted: boolean; cancelled: boolean }> {
  adapter.hideLoading();
  const modal = await adapter.showModal({
    title: '需要相册权限',
    content: `请开启「保存到相册」权限，以便将${mediaLabel}保存到手机相册。`,
    confirmText: '去开启',
    cancelText: '暂不保存',
    showCancel: true,
  });

  if (!modal.confirm) {
    return { granted: false, cancelled: true };
  }

  const setting = await adapter.openSetting();
  return {
    granted: setting.authSetting['scope.writePhotosAlbum'] === true,
    cancelled: false,
  };
}

async function saveMediaToAlbum(
  params: {
    rawUrl: string;
    emptyUrlMessage: string;
    downloadErrorLabel: string;
    mediaLabel: string;
    shareToken?: string;
    apiBaseUrl?: string;
    timeout?: number;
    onProgress?: (progress: number) => void;
    saveFile: (tempFilePath: string) => Promise<void>;
  },
  adapter: WxAdapter,
): Promise<SaveVideoResult> {
  const rawUrl = (params.rawUrl || '').trim();
  if (!rawUrl) {
    throw new Error(params.emptyUrlMessage);
  }

  const downloadUrl = resolveMediaURL(rawUrl, params.shareToken, params.apiBaseUrl, adapter);

  // Step 1: Pre-check photo album permission before downloading media files.
  let preRecovered = false;
  try {
    const currentSetting = await adapter.getSetting();
    if (currentSetting?.authSetting?.['scope.writePhotosAlbum'] === false) {
      const prompt = await promptOpenAlbumSetting(adapter, params.mediaLabel);
      if (!prompt.granted) {
        return {
          saved: false,
          cancelled: prompt.cancelled,
          permissionDenied: true,
          downloadUrl,
        };
      }
      preRecovered = true;
    }
  } catch {
    // Ignore getSetting error and fall back to save-time permission check
  }

  // Step 2: Download media (with optional progress callback).
  const header: Record<string, string> = {};

  // Only send Bearer token & X-DM-Source to our control-plane API, never leak token to external CDN.
  if (!isExternalURL(rawUrl)) {
    header[DM_SOURCE_HEADER] = DM_SOURCE_VALUE;
    const token = adapter.getStorageSync(STORAGE_KEYS.TOKEN).trim();
    if (token) {
      header.Authorization = `Bearer ${token}`;
    }
  }

  const downloadOpts: WxDownloadOptions = {
    url: downloadUrl,
    header: Object.keys(header).length > 0 ? header : undefined,
    timeout: params.timeout ?? 60000,
  };
  if (params.onProgress) {
    downloadOpts.onProgress = params.onProgress;
  }

  const downloaded = await adapter.downloadFile(downloadOpts);

  if (downloaded.statusCode < 200 || downloaded.statusCode >= 300 || !downloaded.tempFilePath) {
    throw new Error(`${params.downloadErrorLabel}（HTTP ${downloaded.statusCode}）`);
  }

  // Step 3: Save to system photo album (with recovery if user rejects first-time prompt).
  try {
    await params.saveFile(downloaded.tempFilePath);
    return {
      saved: true,
      ...(preRecovered ? { retriedAfterSetting: true } : {}),
      filePath: downloaded.tempFilePath,
      downloadUrl,
    };
  } catch (err) {
    if (!isPhotoAlbumAuthDenied(err)) {
      throw err;
    }

    const prompt = await promptOpenAlbumSetting(adapter, params.mediaLabel);
    if (!prompt.granted) {
      return {
        saved: false,
        cancelled: prompt.cancelled,
        permissionDenied: true,
        downloadUrl,
      };
    }

    await params.saveFile(downloaded.tempFilePath);
    return {
      saved: true,
      retriedAfterSetting: true,
      filePath: downloaded.tempFilePath,
      downloadUrl,
    };
  }
}

export function saveVideoToAlbum(
  options: SaveVideoOptions,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<SaveVideoResult> {
  return saveMediaToAlbum(
    {
      rawUrl: options.videoUrl,
      emptyUrlMessage: '视频地址为空，暂无法保存',
      downloadErrorLabel: '视频下载失败',
      mediaLabel: ' Dota 2 高光视频',
      shareToken: options.shareToken,
      apiBaseUrl: options.apiBaseUrl,
      timeout: options.timeout,
      onProgress: options.onProgress,
      saveFile: (tempFilePath) => adapter.saveVideoToPhotosAlbum(tempFilePath),
    },
    adapter,
  );
}

export function saveImageToAlbum(
  options: SaveImageOptions,
  adapter: WxAdapter = getDefaultAdapter(),
): Promise<SaveVideoResult> {
  return saveMediaToAlbum(
    {
      rawUrl: options.imageUrl,
      emptyUrlMessage: '封面地址为空，暂无法保存',
      downloadErrorLabel: '封面下载失败',
      mediaLabel: '高光封面图',
      shareToken: options.shareToken,
      apiBaseUrl: options.apiBaseUrl,
      timeout: options.timeout ?? 30000,
      onProgress: options.onProgress,
      saveFile: (tempFilePath) => {
        if (typeof adapter.saveImageToPhotosAlbum !== 'function') {
          return Promise.reject(new Error('当前运行环境暂不支持保存图片到相册'));
        }
        return adapter.saveImageToPhotosAlbum(tempFilePath);
      },
    },
    adapter,
  );
}
