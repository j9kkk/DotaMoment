import type { RedeemPromoResponse } from '../types/api';
import { apiRequest } from './client';

export function redeemPromoCode(code: string): Promise<RedeemPromoResponse> {
  return apiRequest<RedeemPromoResponse>('/api/promo/redeem', {
    method: 'POST',
    body: JSON.stringify({ code: code.trim() }),
  });
}
