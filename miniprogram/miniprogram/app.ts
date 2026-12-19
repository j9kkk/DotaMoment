import type { AuthMeResponse } from './types/api';
import { getOrCreateSessionKey } from './services/analytics';
import { ensureLogin, getPendingRefCode, savePendingRefCode } from './services/auth';
import { getDefaultAdapter } from './services/wx_adapter';

export interface DotaMomentGlobalData extends Record<string, unknown> {
  me: AuthMeResponse | null;
  pendingRefCode: string;
  sessionKey: string;
  loginPromise: Promise<AuthMeResponse | null> | null;
}

App<DotaMomentGlobalData>({
  globalData: {
    me: null,
    pendingRefCode: '',
    sessionKey: '',
    loginPromise: null,
  },

  onLaunch(options) {
    const adapter = getDefaultAdapter();
    const refFromQuery = (options?.query?.ref || '').trim().toUpperCase();
    if (refFromQuery) {
      savePendingRefCode(refFromQuery, adapter);
    }

    const pendingRef = getPendingRefCode(adapter);
    this.globalData.pendingRefCode = pendingRef;
    this.globalData.sessionKey = getOrCreateSessionKey(adapter);

    this.globalData.loginPromise = ensureLogin(adapter, pendingRef)
      .then((res) => {
        this.globalData.me = res.me;
        this.globalData.pendingRefCode = getPendingRefCode(adapter);
        return res.me;
      })
      .catch(() => null);
  },

  onShow(options) {
    const refFromQuery = (options?.query?.ref || '').trim().toUpperCase();
    if (refFromQuery) {
      savePendingRefCode(refFromQuery, getDefaultAdapter());
      this.globalData.pendingRefCode = refFromQuery;
    }
  },
});
