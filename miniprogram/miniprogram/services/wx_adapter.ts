import type { JSAPIPrepayParams } from '../types/api';

export interface WxStorageAdapter {
  getStorageSync(key: string): string;
  setStorageSync(key: string, value: string): void;
  removeStorageSync(key: string): void;
}

export interface WxRequestOptions {
  url: string;
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
  data?: unknown;
  header?: Record<string, string>;
  timeout?: number;
}

export interface WxRequestResponse<T = unknown> {
  statusCode: number;
  data: T;
  header: Record<string, string>;
}

export interface WxDownloadOptions {
  url: string;
  header?: Record<string, string>;
  timeout?: number;
  onProgress?: (progress: number) => void;
}

export interface WxDownloadResult {
  tempFilePath: string;
  statusCode: number;
}

export interface WxShowModalOptions {
  title: string;
  content: string;
  confirmText?: string;
  cancelText?: string;
  showCancel?: boolean;
}

export interface WxShowToastOptions {
  title: string;
  icon?: 'success' | 'error' | 'loading' | 'none';
  duration?: number;
}

export interface WxAdapter extends WxStorageAdapter {
  request<T = unknown>(options: WxRequestOptions): Promise<WxRequestResponse<T>>;
  login(): Promise<{ code: string }>;
  downloadFile(options: WxDownloadOptions): Promise<WxDownloadResult>;
  saveVideoToPhotosAlbum(filePath: string): Promise<void>;
  saveImageToPhotosAlbum?(filePath: string): Promise<void>;
  requestPayment(params: JSAPIPrepayParams): Promise<void>;
  requestSubscribeMessage(tmplIds: string[]): Promise<Record<string, string>>;
  showModal(options: WxShowModalOptions): Promise<{ confirm: boolean; cancel: boolean }>;
  showToast(options: WxShowToastOptions): Promise<void>;
  showLoading(title: string): Promise<void>;
  hideLoading(): void;
  openSetting(): Promise<{ authSetting: Record<string, boolean | undefined> }>;
  getSetting(): Promise<{ authSetting: Record<string, boolean | undefined> }>;
  setClipboardData(data: string): Promise<void>;
}

function getGlobalWx(): WechatMiniprogram.Wx {
  if (typeof wx === 'undefined') {
    throw new Error('WeChat runtime `wx` is not available; inject a WxAdapter in tests.');
  }
  return wx;
}

export function createDefaultWxAdapter(): WxAdapter {
  return {
    request<T = unknown>(options: WxRequestOptions): Promise<WxRequestResponse<T>> {
      return new Promise((resolve, reject) => {
        getGlobalWx().request<T>({
          url: options.url,
          method: options.method || 'GET',
          data: options.data,
          header: options.header,
          timeout: options.timeout,
          success: (res) =>
            resolve({
              statusCode: res.statusCode,
              data: res.data,
              header: res.header || {},
            }),
          fail: (err) => reject(new Error(err?.errMsg || '网络请求失败')),
        });
      });
    },

    login(): Promise<{ code: string }> {
      return new Promise((resolve, reject) => {
        getGlobalWx().login({
          success: (res) => {
            if (!res.code) {
              reject(new Error(res.errMsg || 'wx.login 未返回有效 code'));
              return;
            }
            resolve({ code: res.code });
          },
          fail: (err) => reject(new Error(err?.errMsg || 'wx.login 调用失败')),
        });
      });
    },

    downloadFile(options: WxDownloadOptions): Promise<WxDownloadResult> {
      return new Promise((resolve, reject) => {
        const task = getGlobalWx().downloadFile({
          url: options.url,
          header: options.header,
          timeout: options.timeout,
          success: (res) =>
            resolve({
              tempFilePath: res.tempFilePath,
              statusCode: res.statusCode,
            }),
          fail: (err) => reject(new Error(err?.errMsg || '文件下载失败')),
        });
        if (task && typeof task.onProgressUpdate === 'function' && options.onProgress) {
          task.onProgressUpdate((res) => {
            options.onProgress?.(res.progress);
          });
        }
      });
    },

    saveVideoToPhotosAlbum(filePath: string): Promise<void> {
      return new Promise((resolve, reject) => {
        getGlobalWx().saveVideoToPhotosAlbum({
          filePath,
          success: () => resolve(),
          fail: (err) => reject(new Error(err?.errMsg || '保存到相册失败')),
        });
      });
    },

    saveImageToPhotosAlbum(filePath: string): Promise<void> {
      return new Promise((resolve, reject) => {
        getGlobalWx().saveImageToPhotosAlbum({
          filePath,
          success: () => resolve(),
          fail: (err) => reject(new Error(err?.errMsg || '保存图片到相册失败')),
        });
      });
    },

    requestPayment(params: JSAPIPrepayParams): Promise<void> {
      return new Promise((resolve, reject) => {
        getGlobalWx().requestPayment({
          timeStamp: params.timeStamp,
          nonceStr: params.nonceStr,
          package: params.package,
          signType: params.signType,
          paySign: params.paySign,
          success: () => resolve(),
          fail: (err) => reject(new Error(err?.errMsg || '支付未完成')),
        });
      });
    },

    requestSubscribeMessage(tmplIds: string[]): Promise<Record<string, string>> {
      return new Promise((resolve, reject) => {
        getGlobalWx().requestSubscribeMessage({
          tmplIds,
          success: (res) => resolve(res || {}),
          fail: (err) => reject(new Error(err?.errMsg || '订阅消息授权失败')),
        });
      });
    },

    showModal(options: WxShowModalOptions): Promise<{ confirm: boolean; cancel: boolean }> {
      return new Promise((resolve, reject) => {
        getGlobalWx().showModal({
          title: options.title,
          content: options.content,
          confirmText: options.confirmText,
          cancelText: options.cancelText,
          showCancel: options.showCancel ?? true,
          confirmColor: '#4493f8',
          cancelColor: '#8b949e',
          success: (res) => resolve({ confirm: Boolean(res.confirm), cancel: Boolean(res.cancel) }),
          fail: (err) => reject(new Error(err?.errMsg || '弹窗失败')),
        });
      });
    },

    showToast(options: WxShowToastOptions): Promise<void> {
      return new Promise((resolve) => {
        getGlobalWx().showToast({
          title: options.title,
          icon: options.icon || 'none',
          duration: options.duration ?? 2000,
          complete: () => resolve(),
        });
      });
    },

    showLoading(title: string): Promise<void> {
      return new Promise((resolve) => {
        getGlobalWx().showLoading({
          title,
          mask: true,
          complete: () => resolve(),
        });
      });
    },

    hideLoading(): void {
      try {
        getGlobalWx().hideLoading();
      } catch {
        // ignore hideLoading errors
      }
    },

    openSetting(): Promise<{ authSetting: Record<string, boolean | undefined> }> {
      return new Promise((resolve, reject) => {
        getGlobalWx().openSetting({
          success: (res) => resolve({ authSetting: res.authSetting || {} }),
          fail: (err) => reject(new Error(err?.errMsg || '打开系统设置失败')),
        });
      });
    },

    getSetting(): Promise<{ authSetting: Record<string, boolean | undefined> }> {
      return new Promise((resolve, reject) => {
        getGlobalWx().getSetting({
          success: (res) => resolve({ authSetting: res.authSetting || {} }),
          fail: (err) => reject(new Error(err?.errMsg || '读取权限设置失败')),
        });
      });
    },

    setClipboardData(data: string): Promise<void> {
      return new Promise((resolve, reject) => {
        getGlobalWx().setClipboardData({
          data,
          success: () => resolve(),
          fail: (err) => reject(new Error(err?.errMsg || '复制失败')),
        });
      });
    },

    getStorageSync(key: string): string {
      try {
        const value = getGlobalWx().getStorageSync(key);
        return typeof value === 'string' ? value : value == null ? '' : String(value);
      } catch {
        return '';
      }
    },

    setStorageSync(key: string, value: string): void {
      try {
        getGlobalWx().setStorageSync(key, value);
      } catch {
        // ignore storage quota errors
      }
    },

    removeStorageSync(key: string): void {
      try {
        getGlobalWx().removeStorageSync(key);
      } catch {
        // ignore
      }
    },
  };
}

let activeAdapter: WxAdapter | null = null;

export function getDefaultAdapter(): WxAdapter {
  if (!activeAdapter) {
    activeAdapter = createDefaultWxAdapter();
  }
  return activeAdapter;
}

export function setDefaultAdapter(adapter: WxAdapter | null): void {
  activeAdapter = adapter;
}
