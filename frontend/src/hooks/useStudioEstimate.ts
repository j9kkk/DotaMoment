import { useEffect, useRef, useState } from 'react';
import { estimateJobCost } from '../api/billing';
import { estimateBatchJobs } from '../api/creator';
import type {
  AuthMeResponse,
  BatchEstimateResponse,
  CustomClipReq,
  PolicyDecision,
} from '../types/api';

interface UseStudioEstimateParams {
  authStatus: 'loading' | 'ready' | 'error';
  auth: AuthMeResponse;
  matchInputMode: 'recent' | 'manual';
  selectedMatchId: number | null;
  manualMatch: string;
  manualSteam: string;
  currentQueriedSteam: string;
  steamQuery: string;
  templateId: string;
  activeTemplateIds: string[];
  force: boolean;
  quality: 'social' | 'high';
  bgm: string;
  removeWatermark: boolean;
  showCallout: boolean;
  customTag: string;
  parsedCustomClipsForEstimate: CustomClipReq[];
}

export function useStudioEstimate({
  authStatus,
  auth,
  matchInputMode,
  selectedMatchId,
  manualMatch,
  manualSteam,
  currentQueriedSteam,
  steamQuery,
  templateId,
  activeTemplateIds,
  force,
  quality,
  bgm,
  removeWatermark,
  showCallout,
  customTag,
  parsedCustomClipsForEstimate,
}: UseStudioEstimateParams) {
  const [estimate, setEstimate] = useState<PolicyDecision | null>(null);
  const [batchEstimate, setBatchEstimate] = useState<BatchEstimateResponse | null>(null);
  const [estimateLoading, setEstimateLoading] = useState(false);
  const [estimateError, setEstimateError] = useState('');
  const estimateSeqRef = useRef(0);

  useEffect(() => {
    if (authStatus !== 'ready') {
      return;
    }
    if (activeTemplateIds.length < 2 && !templateId) {
      setEstimate(null);
      setBatchEstimate(null);
      setEstimateLoading(false);
      return;
    }

    const reqSeq = ++estimateSeqRef.current;
    const controller = new AbortController();
    const isManualMode = matchInputMode === 'manual';
    const rawMatchNum = isManualMode ? Number(manualMatch.trim()) : Number(selectedMatchId || 0);
    const effectiveMatchId =
      Number.isInteger(rawMatchNum) && rawMatchNum > 0 ? rawMatchNum : undefined;
    const rawSteamNum = Number(
      (isManualMode ? manualSteam || steamQuery : currentQueriedSteam || steamQuery).trim(),
    );
    const effectiveSteamId =
      Number.isInteger(rawSteamNum) && rawSteamNum > 0 ? rawSteamNum : undefined;
    const trimmedTag = Array.from(customTag.trim()).slice(0, 32).join('');
    const scopedCustomClips =
      isManualMode && parsedCustomClipsForEstimate.length > 0
        ? parsedCustomClipsForEstimate
        : undefined;

    setEstimateLoading(true);
    setEstimateError('');

    const timer = window.setTimeout(() => {
      if (activeTemplateIds.length >= 2) {
        setEstimate(null);
        estimateBatchJobs(
          {
            match_id: effectiveMatchId,
            steam32_id: effectiveSteamId,
            template_ids: activeTemplateIds,
            force: force || undefined,
            quality,
            bgm,
            watermark: removeWatermark ? false : undefined,
            show_callout: showCallout,
            custom_tag: trimmedTag || undefined,
            custom_clips: scopedCustomClips,
          },
          controller.signal,
        )
          .then((res) => {
            if (reqSeq !== estimateSeqRef.current) return;
            setBatchEstimate(res);
          })
          .catch((e) => {
            if (reqSeq !== estimateSeqRef.current) return;
            if (e instanceof Error && e.name === 'AbortError') return;
            setEstimateError(e instanceof Error ? e.message : '批量计费预估失败');
          })
          .finally(() => {
            if (reqSeq === estimateSeqRef.current && !controller.signal.aborted) {
              setEstimateLoading(false);
            }
          });
      } else {
        setBatchEstimate(null);
        estimateJobCost(
          {
            match_id: effectiveMatchId,
            steam32_id: effectiveSteamId,
            template_id: templateId,
            quality,
            bgm,
            watermark: removeWatermark ? false : undefined,
            show_callout: showCallout,
            custom_tag: trimmedTag || undefined,
            custom_clips: scopedCustomClips,
          },
          controller.signal,
        )
          .then((res) => {
            if (reqSeq !== estimateSeqRef.current) return;
            setEstimate(res);
          })
          .catch((e) => {
            if (reqSeq !== estimateSeqRef.current) return;
            if (e instanceof Error && e.name === 'AbortError') return;
            setEstimateError(e instanceof Error ? e.message : '计费预估失败');
          })
          .finally(() => {
            if (reqSeq === estimateSeqRef.current && !controller.signal.aborted) {
              setEstimateLoading(false);
            }
          });
      }
    }, 300);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    authStatus,
    matchInputMode,
    selectedMatchId,
    activeTemplateIds,
    templateId,
    force,
    quality,
    bgm,
    removeWatermark,
    showCallout,
    customTag,
    manualMatch,
    manualSteam,
    currentQueriedSteam,
    steamQuery,
    parsedCustomClipsForEstimate,
    auth.authenticated,
    auth.balance,
    auth.auth_enabled,
    auth.subscription?.quota_remaining,
    auth.guest_quota.remaining,
  ]);

  return {
    estimate,
    batchEstimate,
    estimateLoading,
    estimateError,
  };
}
