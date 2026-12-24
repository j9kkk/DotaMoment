/**
 * Lightweight strict TypeScript declarations for native WeChat Mini Program globals & APIs.
 */

declare namespace WechatMiniprogram {
  interface GeneralCallbackResult {
    errMsg: string;
  }

  interface RequestSuccessCallbackResult<T = unknown> {
    data: T;
    statusCode: number;
    header: Record<string, string>;
    cookies?: string[];
  }

  interface RequestOption<T = unknown> {
    url: string;
    data?: string | Record<string, unknown> | ArrayBuffer | unknown;
    header?: Record<string, string>;
    timeout?: number;
    method?: 'OPTIONS' | 'GET' | 'HEAD' | 'POST' | 'PUT' | 'DELETE' | 'TRACE' | 'CONNECT' | 'PATCH';
    dataType?: 'json' | '其他';
    responseType?: 'text' | 'arraybuffer';
    success?: (res: RequestSuccessCallbackResult<T>) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface LoginSuccessCallbackResult {
    code: string;
    errMsg: string;
  }

  interface LoginOption {
    timeout?: number;
    success?: (res: LoginSuccessCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface DownloadFileSuccessCallbackResult {
    tempFilePath: string;
    filePath?: string;
    statusCode: number;
  }

  interface DownloadProgressUpdateResult {
    progress: number;
    totalBytesWritten: number;
    totalBytesExpectedToWrite: number;
  }

  interface DownloadTask {
    onProgressUpdate?(callback: (res: DownloadProgressUpdateResult) => void): void;
    abort?(): void;
  }

  interface DownloadFileOption {
    url: string;
    header?: Record<string, string>;
    timeout?: number;
    filePath?: string;
    success?: (res: DownloadFileSuccessCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface SaveVideoToPhotosAlbumOption {
    filePath: string;
    success?: (res: GeneralCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface SaveImageToPhotosAlbumOption {
    filePath: string;
    success?: (res: GeneralCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface RequestPaymentOption {
    timeStamp: string;
    nonceStr: string;
    package: string;
    signType: 'MD5' | 'HMAC-SHA256' | 'RSA' | string;
    paySign: string;
    success?: (res: GeneralCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface RequestSubscribeMessageOption {
    tmplIds: string[];
    success?: (res: Record<string, string>) => void;
    fail?: (err: GeneralCallbackResult & { errCode?: number }) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface ShowModalSuccessCallbackResult {
    confirm: boolean;
    cancel: boolean;
    content?: string;
  }

  interface ShowModalOption {
    title?: string;
    content?: string;
    showCancel?: boolean;
    cancelText?: string;
    cancelColor?: string;
    confirmText?: string;
    confirmColor?: string;
    success?: (res: ShowModalSuccessCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface ShowToastOption {
    title: string;
    icon?: 'success' | 'error' | 'loading' | 'none';
    duration?: number;
    mask?: boolean;
    success?: (res: GeneralCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface ShowLoadingOption {
    title: string;
    mask?: boolean;
    success?: (res: GeneralCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface AuthSetting {
    'scope.writePhotosAlbum'?: boolean;
    [scope: string]: boolean | undefined;
  }

  interface OpenSettingSuccessCallbackResult {
    authSetting: AuthSetting;
  }

  interface OpenSettingOption {
    withSubscriptions?: boolean;
    success?: (res: OpenSettingSuccessCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface GetSettingOption {
    withSubscriptions?: boolean;
    success?: (res: OpenSettingSuccessCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface SetClipboardDataOption {
    data: string;
    success?: (res: GeneralCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface NavigateOption {
    url: string;
    success?: (res: GeneralCallbackResult) => void;
    fail?: (err: GeneralCallbackResult) => void;
    complete?: (res: GeneralCallbackResult) => void;
  }

  interface AppLaunchOptions {
    path?: string;
    scene?: number;
    query?: Record<string, string | undefined>;
  }

  interface CustomShareContent {
    title?: string;
    path?: string;
    imageUrl?: string;
  }

  interface ShareAppMessageOption {
    from: 'button' | 'menu' | string;
    target?: unknown;
    webViewUrl?: string;
  }

  interface CustomEvent<D = Record<string, unknown>, T = Record<string, unknown>> {
    type: string;
    timeStamp: number;
    detail: D;
    currentTarget: {
      id: string;
      dataset: T;
    };
    target: {
      id: string;
      dataset: T;
    };
  }

  interface AccountInfo {
    miniProgram?: {
      appId?: string;
      envVersion?: 'develop' | 'trial' | 'release' | string;
      version?: string;
    };
  }

  interface Wx {
    getAccountInfoSync?(): AccountInfo;
    request<T = unknown>(option: RequestOption<T>): void;
    login(option: LoginOption): void;
    downloadFile(option: DownloadFileOption): DownloadTask | void;
    saveVideoToPhotosAlbum(option: SaveVideoToPhotosAlbumOption): void;
    saveImageToPhotosAlbum(option: SaveImageToPhotosAlbumOption): void;
    requestPayment(option: RequestPaymentOption): void;
    requestSubscribeMessage(option: RequestSubscribeMessageOption): void;
    showModal(option: ShowModalOption): void;
    showToast(option: ShowToastOption): void;
    showLoading(option: ShowLoadingOption): void;
    hideLoading(option?: { success?: () => void; fail?: () => void }): void;
    openSetting(option: OpenSettingOption): void;
    getSetting(option: GetSettingOption): void;
    setClipboardData(option: SetClipboardDataOption): void;
    navigateTo(option: NavigateOption): void;
    redirectTo(option: NavigateOption): void;
    switchTab(option: NavigateOption): void;
    reLaunch(option: NavigateOption): void;
    navigateBack(option?: { delta?: number }): void;
    stopPullDownRefresh(): void;
    getStorageSync<T = unknown>(key: string): T;
    setStorageSync(key: string, data: unknown): void;
    removeStorageSync(key: string): void;
  }

  interface AppInstance<T extends Record<string, unknown> = Record<string, unknown>> {
    globalData: T;
    onLaunch?: (options: AppLaunchOptions) => void;
    onShow?: (options: AppLaunchOptions) => void;
    onHide?: () => void;
    [key: string]: unknown;
  }

  interface PageInstance<
    D extends Record<string, unknown> = Record<string, unknown>,
  > {
    data: D;
    setData(partial: Partial<D> & Record<string, unknown>, callback?: () => void): void;
    route?: string;
    options?: Record<string, string | undefined>;
    onLoad?: (query: Record<string, string | undefined>) => void;
    onShow?: () => void;
    onReady?: () => void;
    onHide?: () => void;
    onUnload?: () => void;
    onPullDownRefresh?: () => void;
    onReachBottom?: () => void;
    onShareAppMessage?: (option: ShareAppMessageOption) => CustomShareContent;
    onShareTimeline?: () => { title?: string; query?: string; imageUrl?: string };
  }

  type AppOptions<T extends Record<string, unknown>> = {
    globalData: T;
    onLaunch?: (this: AppInstance<T>, options: AppLaunchOptions) => void;
    onShow?: (this: AppInstance<T>, options: AppLaunchOptions) => void;
    onHide?: (this: AppInstance<T>) => void;
    [key: string]: unknown;
  };

  type PageOptions<
    D extends Record<string, unknown>,
    M extends Record<string, unknown>,
  > = {
    data?: D;
    onLoad?: (query: Record<string, string | undefined>) => void;
    onShow?: () => void;
    onReady?: () => void;
    onHide?: () => void;
    onUnload?: () => void;
    onPullDownRefresh?: () => void;
    onReachBottom?: () => void;
    onShareAppMessage?: (option: ShareAppMessageOption) => CustomShareContent;
    onShareTimeline?: () => { title?: string; query?: string; imageUrl?: string };
  } & M &
    ThisType<PageInstance<D> & M>;
}

declare const wx: WechatMiniprogram.Wx;
declare function App<T extends Record<string, unknown>>(
  options: WechatMiniprogram.AppOptions<T>,
): void;
declare function Page<
  D extends Record<string, unknown>,
  M extends Record<string, unknown>,
>(options: WechatMiniprogram.PageOptions<D, M>): void;
declare function getApp<T extends Record<string, unknown> = Record<string, unknown>>():
  WechatMiniprogram.AppInstance<T>;
declare function getCurrentPages(): Array<WechatMiniprogram.PageInstance>;
