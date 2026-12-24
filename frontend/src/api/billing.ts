import type {
  BillingBalanceResponse,
  BillingPlansResponse,
  CancelOrderResponse,
  CreateOrderRequest,
  CreateOrderResponse,
  EstimateRequest,
  LedgerResponse,
  OrderDetailResponse,
  OrderListResponse,
  PolicyDecision,
  SandboxPayResponse,
} from '../types/api';
import { apiRequest } from './client';

export function getBillingPlans(): Promise<BillingPlansResponse> {
  return apiRequest<BillingPlansResponse>('/api/billing/plans');
}

export function getBillingBalance(): Promise<BillingBalanceResponse> {
  return apiRequest<BillingBalanceResponse>('/api/billing/balance');
}

export function getBillingLedger(limit = 30, offset = 0): Promise<LedgerResponse> {
  return apiRequest<LedgerResponse>(
    `/api/billing/ledger?limit=${encodeURIComponent(String(limit))}&offset=${encodeURIComponent(String(offset))}`,
  );
}

export function estimateJobCost(req: EstimateRequest, signal?: AbortSignal): Promise<PolicyDecision> {
  return apiRequest<PolicyDecision>('/api/billing/estimate', {
    method: 'POST',
    body: JSON.stringify(req),
    signal,
  });
}

export function createOrder(req: CreateOrderRequest): Promise<CreateOrderResponse> {
  return apiRequest<CreateOrderResponse>('/api/billing/orders', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export function listOrders(limit = 20, offset = 0): Promise<OrderListResponse> {
  return apiRequest<OrderListResponse>(
    `/api/billing/orders?limit=${encodeURIComponent(String(limit))}&offset=${encodeURIComponent(String(offset))}`,
  );
}

export function getOrder(orderNo: string, sync = false): Promise<OrderDetailResponse> {
  const qs = sync ? '?sync=1' : '';
  return apiRequest<OrderDetailResponse>(
    `/api/billing/orders/${encodeURIComponent(orderNo)}${qs}`,
  );
}

export function sandboxPayOrder(orderNo: string): Promise<SandboxPayResponse> {
  return apiRequest<SandboxPayResponse>(
    `/api/billing/sandbox/pay/${encodeURIComponent(orderNo)}`,
    { method: 'POST' },
  );
}

export function cancelOrder(orderNo: string): Promise<CancelOrderResponse> {
  return apiRequest<CancelOrderResponse>(
    `/api/billing/orders/${encodeURIComponent(orderNo)}/cancel`,
    { method: 'POST' },
  );
}
