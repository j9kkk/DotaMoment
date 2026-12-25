import type { AuthMeResponse } from './types/api';
import { getOrCreateSessionKey } from './services/analytics';
import { listTemplates } from './services/api';
import {
  clearAuthCache,
  ensureLogin,
  getPendingRefCode,
  savePendingRefCode,
} from './services/auth';
import { loadCatalog, registerTemplateNames } from './services/catalog';
import { isPlaceholderApiBaseUrl } from './services/config';
import { parseSceneParams } from './services/format';
import { onUnauthorized } from './services/request';
import { getDefaultAdapter } from './services/wx_adapter';

export interface DotaMomentGlobalData extends Record<string, unknown> {
  me: AuthMeResponse | null;
  pendingRefCode: string;
  pendingRefDirty: boolean;
  pendingTemplateId: string;
  pendingBgm?: string | null;
  pendingShowCallout?: boolean | null;
  pendingSteam32?: string;
  sessionKey: string;
  loginPromise: Promise<AuthMeResponse | null> | null;
}

App<DotaMomentGlobalData>({
  globalData: {
    me: null,
    pendingRefCode: '',
    pendingRefDirty: false,
    pendingTemplateId: '',
    pendingBgm: null,
    pendingShowCallout: null,
    pendingSteam32: '',
    sessionKey: '',
    loginPromise: null,
  },

  onLaunch(options) {
    const adapter = getDefaultAdapter();

    onUnauthorized(() => {
      this.globalData.me = null;
      this.globalData.loginPromise = null;
      clearAuthCache();
    });

    const sceneParams = parseSceneParams(options?.query?.scene);
    const refFromQuery = (options?.query?.ref || sceneParams.ref || '').trim().toUpperCase();
    if (refFromQuery) {
      savePendingRefCode(refFromQuery, adapter);
    }

    const pendingRef = getPendingRefCode(adapter);
    this.globalData.pendingRefCode = pendingRef;
    this.globalData.sessionKey = getOrCreateSessionKey(adapter);

    if (isPlaceholderApiBaseUrl(adapter)) {
      this.globalData.loginPromise = null;
      return;
    }

    void loadCatalog(adapter);
    void listTemplates(adapter)
      .then((res) => registerTemplateNames(res.templates || [], adapter))
      .catch(() => undefined);

    this.globalData.loginPromise = ensureLogin({ adapter, pendingRefCode: pendingRef })
      .then((res) => {
        if (res.me.auth_error !== 'SESSION_EXPIRED') {
          this.globalData.me = res.me;
        }
        this.globalData.pendingRefCode = getPendingRefCode(adapter);
        return this.globalData.me;
      })
      .catch(() => null);
  },

  onShow(options) {
    const sceneParams = parseSceneParams(options?.query?.scene);
    const refFromQuery = (options?.query?.ref || sceneParams.ref || '').trim().toUpperCase();
    if (refFromQuery) {
      const alreadyReferred = Boolean(this.globalData.me?.user?.referred_by);
      if (!alreadyReferred) {
        savePendingRefCode(refFromQuery, getDefaultAdapter());
        this.globalData.pendingRefCode = refFromQuery;
        this.globalData.pendingRefDirty = true;
      }
    }
  },
});
