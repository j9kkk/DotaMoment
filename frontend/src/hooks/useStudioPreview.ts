import { useCallback, useEffect, useRef, useState } from 'react';
import { ApiError } from '../api/client';
import { getPreviewStatus, previewMatch } from '../api/creator';
import type { PreviewSubmitError } from '../components/HighlightPreviewModal';
import type { CustomClipReq, PreviewResponse, PreviewStatusResponse } from '../types/api';

interface UseStudioPreviewParams {
  onSubmitClips: (params: {
    matchId: number;
    steam32Id: number;
    customClips: CustomClipReq[];
    clipSource: 'preview';
  }) => Promise<void>;
  onCustomTagWarning: (msg: string) => void;
}

export function useStudioPreview({ onSubmitClips, onCustomTagWarning }: UseStudioPreviewParams) {
  const [previewTarget, setPreviewTarget] = useState<{ matchId: number; steam32Id: number } | null>(
    null,
  );
  const [previewData, setPreviewData] = useState<PreviewResponse | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewStatus, setPreviewStatus] = useState<PreviewStatusResponse | null>(null);
  const [previewError, setPreviewError] = useState('');
  const [previewSubmitError, setPreviewSubmitError] = useState<PreviewSubmitError | null>(null);
  const [previewSubmitting, setPreviewSubmitting] = useState(false);
  const previewAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => previewAbortRef.current?.abort();
  }, []);

  const openHighlightPreview = useCallback(
    async (matchId: number, steam32Id: number, forceReparse = false) => {
      previewAbortRef.current?.abort();
      const controller = new AbortController();
      previewAbortRef.current = controller;

      setPreviewTarget({ matchId, steam32Id });
      setPreviewLoading(true);
      setPreviewError('');
      setPreviewStatus(null);
      setPreviewSubmitError(null);
      if (!forceReparse) setPreviewData(null);

      try {
        const res = await previewMatch(
          matchId,
          { steam32_id: steam32Id, force: forceReparse },
          controller.signal,
        );
        setPreviewData(res);
      } catch (e) {
        if (e instanceof Error && e.name === 'AbortError') return;
        setPreviewError(e instanceof Error ? e.message : '预览解析失败');
      } finally {
        if (!controller.signal.aborted) {
          setPreviewLoading(false);
          setPreviewStatus(null);
        }
      }
    },
    [],
  );

  useEffect(() => {
    if (!previewTarget || !previewLoading) return;
    let disposed = false;
    const poll = () => {
      getPreviewStatus(previewTarget.matchId, previewTarget.steam32Id)
        .then((st) => {
          if (!disposed) setPreviewStatus(st);
        })
        .catch(() => {
          // 轮询状态失败不影响主预览请求
        });
    };
    const timer = window.setInterval(poll, 1200);
    return () => {
      disposed = true;
      window.clearInterval(timer);
    };
  }, [previewTarget, previewLoading]);

  const closePreview = useCallback(() => {
    previewAbortRef.current?.abort();
    setPreviewTarget(null);
    setPreviewLoading(false);
    setPreviewStatus(null);
    setPreviewSubmitError(null);
  }, []);

  const handleSubmitFromPreview = useCallback(
    async (selectedClips: CustomClipReq[]) => {
      if (!previewTarget) return;
      setPreviewSubmitting(true);
      setPreviewSubmitError(null);
      onCustomTagWarning('');
      try {
        await onSubmitClips({
          matchId: previewTarget.matchId,
          steam32Id: previewTarget.steam32Id,
          customClips: selectedClips,
          clipSource: 'preview',
        });
        setPreviewTarget(null);
        setPreviewSubmitError(null);
      } catch (e) {
        if (e instanceof ApiError) {
          if (e.code === 'CONTENT_UNSAFE') {
            const detail = e.message || '自定义角标包含违规内容，请修改后重试';
            onCustomTagWarning(detail);
            setPreviewSubmitError({
              code: e.code,
              message: `自定义角标内容安全审核未通过：${detail}`,
            });
          } else if (e.code === 'INSUFFICIENT_CREDITS') {
            const needCredits =
              e.requiredCredits != null && e.availableCredits != null
                ? Math.max(1, e.requiredCredits - e.availableCredits)
                : undefined;
            const detail =
              e.requiredCredits != null && e.availableCredits != null
                ? `（需 ${e.requiredCredits} 积分，当前可用 ${e.availableCredits} 积分）`
                : '';
            setPreviewSubmitError({
              code: e.code,
              message: `${e.message || '当前积分余额不足'}${detail}`,
              needCredits,
            });
          } else if (e.code === 'FEATURE_REQUIRES_LOGIN' || e.code === 'GUEST_QUOTA_EXCEEDED') {
            setPreviewSubmitError({
              code: e.code,
              message: e.message || '请登录后继续使用该功能',
            });
          } else if (e.code === 'SUBSCRIPTION_REQUIRED') {
            setPreviewSubmitError({
              code: e.code,
              message: e.message || '该功能为创作者月卡/季卡专属权益',
            });
          } else {
            setPreviewSubmitError({
              code: e.code,
              message: e.message || '预览选片提交失败',
            });
          }
        } else {
          setPreviewSubmitError({
            message: `预览选片提交失败：${e instanceof Error ? e.message : '未知错误'}`,
          });
        }
      } finally {
        setPreviewSubmitting(false);
      }
    },
    [onCustomTagWarning, onSubmitClips, previewTarget],
  );

  const clearSubmitError = useCallback(() => {
    setPreviewSubmitError(null);
  }, []);

  return {
    previewTarget,
    previewData,
    previewLoading,
    previewStatus,
    previewError,
    previewSubmitError,
    previewSubmitting,
    openHighlightPreview,
    closePreview,
    clearSubmitError,
    handleSubmitFromPreview,
  };
}
