export interface APIErrorPayload {
  error: string;
  code?:
    | 'CONTENT_UNSAFE'
    | 'FEATURE_REQUIRES_LOGIN'
    | 'GUEST_QUOTA_EXCEEDED'
    | 'INSUFFICIENT_CREDITS'
    | 'SUBSCRIPTION_REQUIRED'
    | 'PRESET_LIMIT_EXCEEDED'
    | 'JOB_NOT_DONE'
    | 'WATCH_NOT_CONFIGURED'
    | 'RATE_LIMITED'
    | 'LOGIN_LOCKED'
    | 'EMAIL_ALREADY_EXISTS'
    | 'CODE_REQUIRED'
    | 'CODE_INVALID'
    | 'CODE_EXPIRED'
    | 'CODE_TOO_MANY_ATTEMPTS'
    | 'HAS_INFLIGHT_JOBS'
    | 'PROMO_NOT_FOUND'
    | 'PROMO_DISABLED'
    | 'PROMO_EXPIRED'
    | 'PROMO_EXHAUSTED'
    | 'PROMO_ALREADY_REDEEMED'
    | 'FORBIDDEN'
    | 'UNAUTHORIZED'
    | string;
  retry_after_sec?: number;
  required_credits?: number;
  available_credits?: number;
  decision?: PolicyDecision;
}

export interface User {
  user_id: string;
  email?: string;
  email_verified?: boolean;
  phone?: string;
  has_password?: boolean;
  wechat_bound?: boolean;
  role: 'user' | 'admin' | string;
  nickname: string;
  avatar_url?: string;
  steam32_id: number;
  referral_code: string;
  referred_by?: string;
  status: 'active' | 'banned' | string;
  created_at: string;
  updated_at: string;
}

export interface GuestQuotaStatus {
  day: string;
  used: number;
  limit: number;
  remaining: number;
}

export interface AuthFeatures {
  email_auth_enabled?: boolean;
  email_verify_required?: boolean;
  email_provider?: 'sandbox' | 'smtp' | string;
  dev_login_enabled: boolean;
  wechat_web_enabled: boolean;
  wechat_mp_enabled: boolean;
  payment_provider: 'sandbox' | 'wechat_v3' | string;
  notify_provider?: string;
  subscribe_template_id?: string;
  admin_dev_open?: boolean;
  watcher_enabled?: boolean;
  storage_backend?: string;
  outputs_ttl_days?: number;
  clips_ttl_days?: number;
}

export interface Subscription {
  subscription_id: string;
  user_id: string;
  plan_code: 'creator_monthly' | 'creator_quarterly' | string;
  status: 'active' | 'expired' | 'cancelled' | string;
  started_at: string;
  expires_at: string;
  monthly_quota: number;
  used_quota: number;
  quota_remaining: number;
  quota_reset_at: string;
  source_order_no?: string;
}

export interface AuthMeResponse {
  auth_enabled: boolean;
  authenticated: boolean;
  is_guest: boolean;
  guest_id: string;
  user: User | null;
  balance: number;
  frozen: number;
  unlimited_credits?: boolean;
  subscription: Subscription | null;
  guest_quota: GuestQuotaStatus;
  features: AuthFeatures;
  auth_error?: string;
}

export type EmailCodePurpose = 'register' | 'reset_password' | 'bind_email';

export interface SendEmailCodeRequest {
  email: string;
  purpose: EmailCodePurpose;
}

export interface SendEmailCodeResponse {
  ok: boolean;
  expires_in: number;
  cooldown_sec: number;
  sandbox_code?: string;
}

export interface EmailRegisterRequest {
  email: string;
  password: string;
  code?: string;
  nickname?: string;
  steam32_id?: number;
  referral_code?: string;
}

export interface EmailLoginRequest {
  email: string;
  password: string;
}

export interface EmailAuthResponse {
  token: string;
  expires_at: string;
  user: User;
  is_new_user?: boolean;
}

export interface ResetPasswordRequest {
  email: string;
  code: string;
  new_password: string;
}

export interface ResetPasswordResponse {
  ok: boolean;
  revoked_sessions: number;
}

export interface UpdateEmailRequest {
  email: string;
  code?: string;
  current_password?: string;
  new_password?: string;
}

export interface UpdatePasswordRequest {
  current_password?: string;
  new_password: string;
}

export interface UpdateProfileRequest {
  nickname?: string;
  avatar_url?: string;
}

export interface SessionInfo {
  session_id: string;
  client_type: string;
  user_agent: string;
  client_ip: string;
  is_current: boolean;
  created_at: string;
  last_seen_at: string;
  expires_at: string;
}

export interface DeleteAccountRequest {
  password?: string;
  confirm: string;
}

export interface AuditLogEntry {
  id: number;
  actor_id: string;
  target_user_id: string;
  action: string;
  result: string;
  client_ip: string;
  user_agent: string;
  detail: string;
  created_at: string;
}

export interface DevLoginRequest {
  username: string;
  nickname?: string;
  role?: 'user' | 'admin';
  steam32_id?: number;
  initial_credits?: number;
}

export interface DevLoginResponse {
  token: string;
  expires_at: string;
  user: User;
}

export interface WeChatQRResponse {
  authorize_url: string;
  state: string;
  expires_in: number;
}

export interface ReferralStats {
  invited_count: number;
  rewarded_count: number;
  total_earned_credits: number;
}

export interface ReferralMilestone {
  key: string;
  target_count: number;
  reward_kind: 'credits' | 'trial_sub' | string;
  reward_value: number;
  reward_label: string;
  unlocked: boolean;
  unlocked_at?: string | null;
}

export interface ReferralNextMilestone {
  key: string;
  target_count: number;
  remaining: number;
  reward_label: string;
}

export interface ReferralInfoResponse {
  referral_code: string;
  share_url: string;
  referred_by: string;
  reward_inviter: number;
  reward_invitee: number;
  stats: ReferralStats;
  milestones?: ReferralMilestone[];
  next_milestone?: ReferralNextMilestone | null;
}

export interface BindReferralResponse {
  ok: boolean;
  inviter_user_id: string;
  inviter_nickname: string;
}

export interface Template {
  id: string;
  template_hash?: string;
  name: string;
  description: string;
  tier?: 'free' | 'pro' | string;
  status?: 'ga' | 'beta' | 'experimental' | 'hidden' | string;
  tags?: string[];
  aspect: '16:9' | '9:16' | string;
  width: number;
  height: number;
  fps: number;
  is_default: boolean;
  default_bgm?: string;
  is_premium?: boolean;
  extra_credits?: number;
  has_sample?: boolean;
  sample_url?: string;
  poster_url?: string;
  editing_mode?: string;
  editing_preset?: string;
  is_montage?: boolean;
  callout_enabled?: boolean;
}

export interface TemplatesResponse {
  default_template_id: string;
  templates: Template[];
}

export interface BgmCatalogItem {
  id: string;
  name: string;
  genre?: string;
  mood?: string;
  bpm?: number;
  duration_sec?: number;
  file?: string;
  beats_file?: string;
  license?: string;
  author?: string;
  source?: string;
  preview_url?: string;
}

export interface BgmCatalogResponse {
  items: BgmCatalogItem[];
}

export interface TemplateRecommendation {
  template_id: string;
  score: number;
  reasons?: string[];
}

export interface RoleProfile {
  early: 'core' | 'support' | 'flex' | string;
  late: 'core' | 'support' | 'flex' | string;
  arc: 'steady_core' | 'steady_support' | 'support_to_core' | 'core_to_support' | 'flex' | string;
  confidence: number;
}

export interface RecentMatch {
  match_id: number;
  hero_id: number;
  hero_cn: string;
  win: boolean;
  kills: number;
  deaths: number;
  assists: number;
  duration: number;
  start_time: number;
  game_mode: number;
  lobby_type?: number;
  replay_expired: boolean;
}

export interface RecentMatchesResult {
  matches: RecentMatch[];
  playerName: string;
  historyUnavailable: boolean;
  cacheStale: boolean;
}

export interface CustomClipReq {
  start_sec: number;
  end_sec: number;
  label?: string;
  type?: string;
  tags?: string[];
  camera?: CameraPlan;
  summary?: string;
}

export type ClipSource = 'custom' | 'preview' | '';

export interface RenderOptions {
  quality?: 'social' | 'high' | string;
  bgm?: string;
  watermark?: boolean | null;
  show_callout?: boolean;
  custom_tag?: string;
  custom_clips?: CustomClipReq[];
  clip_source?: ClipSource | string;
}

export type ViewMode = 'hero_chase' | 'player_view' | 'directed' | 'free' | string;

export interface CameraCue {
  at_sec: number;
  mode: ViewMode;
  subject_slot?: number;
  shoulder_view?: boolean;
}

export interface CameraPlan {
  mode: ViewMode;
  reason?: string;
  cues?: CameraCue[];
}

export interface KeyEvent {
  sec: number;
  type: string;
  target?: string;
  role?: 'setup' | 'climax' | 'aftermath' | string;
  weight?: number;
  detail?: string;
  desc?: string;
  target_slot?: number;
}

export type PreviewKeyEvent = KeyEvent;

export interface Clip {
  id: string;
  type: string;
  label: string;
  label_cn?: string;
  start_tick: number;
  end_tick: number;
  start_sec: number;
  end_sec: number;
  score: number;
  summary?: string;
  key_events?: KeyEvent[];
  tags?: string[];
  camera?: CameraPlan;
}

export interface HighlightsKDA {
  kills: number;
  deaths: number;
  assists: number;
}

export interface Highlights {
  schema_version?: number;
  analyzer_version?: string;
  match_id: number;
  steam32_id: number;
  player_slot: number;
  hero_id?: number;
  hero_slug?: string;
  hero_name: string;
  hero_cn?: string;
  kda?: HighlightsKDA | null;
  kills?: number;
  deaths?: number;
  assists?: number;
  win?: boolean;
  duration_sec?: number;
  match_duration_sec?: number;
  tick_rate: number;
  replay_url?: string;
  role_profile?: RoleProfile;
  clips: Clip[];
}

export type JobStatus = 'analyzing' | 'ready_to_render' | 'rendering' | 'done' | 'failed' | 'cancelled';
export type BillingState = 'none' | 'guest_quota' | 'sub_quota' | 'frozen' | 'settled' | 'refunded';

export interface QueueInfo {
  ahead_rendering: number;
  ahead_queued: number;
  ahead_analyzing: number;
  ahead_total: number;
  queue_total: number;
  analyze_queue_position?: number;
  active_workers: number;
  worker_online: boolean;
  eta_start_sec: number;
  eta_done_sec: number;
  is_master_reuse: boolean;
  priority_tier: 'vip' | 'standard' | 'guest' | string;
  may_be_preempted: boolean;
}

export interface QueueEstimate {
  load_level: 'idle' | 'normal' | 'busy' | 'offline' | string;
  queue_depth: number;
  rendering_count: number;
  analyzing_count: number;
  active_workers: number;
  worker_online: boolean;
  ahead_total: number;
  eta_start_sec: number;
  eta_done_sec: number;
  vip_eta_done_sec?: number;
  is_master_reuse: boolean;
  avg_cold_render_sec: number;
  avg_reuse_render_sec: number;
}

export interface PreviewStatusResponse {
  match_id: number;
  steam32_id: number;
  state: 'cached' | 'running' | 'idle' | string;
  stage: string;
  progress: number;
  detail?: string;
  analyze_queue_position?: number;
  elapsed_sec: number;
}

export interface Job {
  job_id: string;
  batch_id?: string;
  match_id: number;
  steam32_id: number;
  template_id: string;
  priority: number;
  render_options?: RenderOptions;
  queue_position: number;
  queue_info?: QueueInfo;
  status: JobStatus | string;
  stage: string;
  stage_detail?: string;
  progress: number;
  error?: string;
  highlights?: Highlights;
  video_url?: string;
  poster_url?: string;
  cover_url?: string;
  retry_count?: number;
  worker_id?: string;
  user_id?: string;
  cost_credits?: number;
  billing_state?: BillingState | string;
  share_token?: string;
  is_public?: boolean;
  is_featured?: boolean;
  view_count?: number;
  like_count?: number;
  liked_by_me?: boolean;
  media_expired?: boolean;
  media_expired_at?: string;
  media_expires_at?: string;
  master_reused?: boolean;
  ready_at?: string;
  render_started_at?: string;
  finished_at?: string;
  created_at: string;
  updated_at: string;
}

export interface CreateJobRequest {
  match_id: number;
  steam32_id: number;
  template_id: string;
  force?: boolean;
  quality?: 'social' | 'high' | string;
  bgm?: string;
  watermark?: boolean | null;
  show_callout?: boolean;
  custom_tag?: string;
  custom_clips?: CustomClipReq[];
  clip_source?: ClipSource | string;
}

export interface CreateJobResponse {
  job_id: string;
  batch_id?: string;
  status: string;
  template_id: string;
  render_options?: RenderOptions;
  reused?: boolean;
  priority?: number;
  cost_credits?: number;
  billing_state?: BillingState | string;
  share_token?: string;
}

export interface CostBreakdownItem {
  code: string;
  label: string;
  credits: number;
}

export interface PolicyDecision {
  allowed: boolean;
  denial_code?: string;
  denial_message?: string;
  plan_used: 'open' | 'guest' | 'credits' | 'creator_sub' | 'admin' | string;
  billing_mode: 'none' | 'guest_quota' | 'sub_quota' | 'credits' | string;
  priority: number;
  cost_credits: number;
  unlimited_credits?: boolean;
  effective_quality: string;
  effective_watermark: boolean;
  has_master_tape: boolean;
  breakdown: CostBreakdownItem[];
  available_credits: number;
  sub_quota_remaining: number;
  queue_estimate?: QueueEstimate;
}

export interface EstimateRequest {
  match_id?: number;
  steam32_id?: number;
  template_id: string;
  quality: string;
  bgm?: string;
  watermark?: boolean | null;
  show_callout?: boolean;
  custom_tag?: string;
  custom_clips?: CustomClipReq[];
  clip_source?: ClipSource | string;
}

export interface SKU {
  sku: string;
  kind: 'credits' | 'subscription' | string;
  name: string;
  description: string;
  amount_fen: number;
  currency: string;
  credits?: number;
  plan_code?: string;
  duration_days?: number;
  monthly_quota?: number;
  badge?: string;
}

export interface PricingSummary {
  base_render_credits: number;
  master_reuse_credits: number;
  premium_template_credits: number;
  quality_high_credits: number;
  no_watermark_credits: number;
  custom_tag_credits: number;
  custom_clips_credits: number;
  signup_bonus_credits: number;
  referral_inviter_credits: number;
  referral_invitee_credits: number;
  premium_template_ids: string[];
}

export interface BillingPlansResponse {
  plans: SKU[];
  pricing: PricingSummary;
}

export interface BillingBalanceResponse {
  user_id: string;
  balance: number;
  frozen: number;
  unlimited_credits?: boolean;
  total_earned: number;
  total_spent: number;
  subscription: Subscription | null;
}

export interface LedgerEntry {
  id: number;
  user_id: string;
  kind: string;
  delta_balance: number;
  delta_frozen: number;
  balance_after: number;
  frozen_after: number;
  ref_type?: string;
  ref_id?: string;
  note?: string;
  created_at: string;
}

export interface LedgerResponse {
  items: LedgerEntry[];
  total: number;
  limit: number;
  offset: number;
}

export interface JSAPIPrepayParams {
  timeStamp: string;
  nonceStr: string;
  package: string;
  signType: string;
  paySign: string;
}

export interface Order {
  order_no: string;
  user_id: string;
  sku: string;
  title: string;
  amount_fen: number;
  currency: string;
  channel: 'sandbox' | 'native' | 'jsapi' | string;
  provider: 'sandbox' | 'wechat_v3' | string;
  status: 'pending' | 'paid' | 'closed' | 'refunded' | string;
  pay_url?: string;
  prepay_params?: JSAPIPrepayParams | null;
  provider_trade_no?: string;
  paid_at?: string | null;
  expires_at: string;
  created_at: string;
  updated_at: string;
}

export interface CreateOrderRequest {
  sku: string;
  channel: 'native' | 'jsapi' | 'sandbox';
}

export interface CreateOrderResponse {
  order: Order;
  pay_url: string;
  prepay_params: JSAPIPrepayParams | null;
}

export interface OrderDetailResponse {
  order: Order;
}

export interface OrderListResponse {
  items: Order[];
  total: number;
}

export interface SandboxPayResponse {
  ok: boolean;
  order: Order;
}

export interface CancelOrderResponse {
  ok?: boolean;
  order: Order;
}

export interface AdminWorkerItem {
  worker_id: string;
  capability?: 'full' | 'gpu_record' | 'compose_only' | string;
  online: boolean;
  status?: 'online' | 'offline' | string;
  first_seen_at?: string;
  last_seen_at: string;
  last_seen_sec?: number;
  uptime_sec?: number;
  jobs_claimed?: number;
}

export interface AdminOverview {
  users_total: number;
  active_subs: number;
  jobs_total: number;
  jobs_today: number;
  jobs_by_status: Record<string, number>;
  queue_depth: number;
  inflight_jobs: number;
  revenue_fen_total: number;
  revenue_fen_today: number;
  paid_orders_total: number;
  worker_online: boolean;
  active_workers: number;
  worker_count?: number;
  total_workers?: number;
  workers?: AdminWorkerItem[];
}

export interface BackupStatus {
  enabled: boolean;
  interval_hours: number;
  upload_s3: boolean;
  last_run_at?: string;
  last_success_at?: string;
  last_path?: string;
  last_s3_key?: string;
  last_size_bytes?: number;
  last_error?: string;
  total_success: number;
  total_failures: number;
}

export interface AdminMetricsSummary {
  window_hours: number;
  queue_depth: Record<string, number>;
  jobs_24h_done: number;
  jobs_24h_failed: number;
  jobs_24h_cancelled: number;
  master_hit_rate_pct: number;
  master_hits_24h: number;
  master_misses_24h: number;
  median_analyze_sec: number;
  median_render_cold_sec: number;
  median_render_reuse_sec: number;
  failure_breakdown_24h: Record<string, number>;
  disk_free_bytes: number;
  workers_by_capability: Record<string, number>;
  process_metrics: {
    opendota_requests_total: number;
    opendota_429_total: number;
    rate_limit_rejected: Record<string, number>;
    master_tape_events: Record<string, number>;
    failure_categories: Record<string, number>;
  };
  backup: BackupStatus;
  generated_at: string;
}

export interface AdminOrderRefundResult {
  ok: boolean;
  order: Order;
  clawed_back_credits?: number;
  subscription_cancelled?: boolean;
  already_refunded?: boolean;
}

export interface AdminJobCancelResult {
  ok: boolean;
  job_id: string;
  user_id?: string;
  status?: string;
  billing_state?: string;
  refunded?: boolean;
  reason?: string;
}

export interface AdminJobItem {
  job_id: string;
  batch_id?: string;
  user_id: string;
  match_id: number;
  steam32_id: number;
  template_id: string;
  status: string;
  stage: string;
  progress: number;
  priority: number;
  cost_credits: number;
  billing_state: string;
  retry_count: number;
  worker_id?: string;
  error?: string;
  is_public?: boolean;
  is_featured?: boolean;
  view_count?: number;
  like_count?: number;
  created_at: string;
  updated_at: string;
}

export interface AdminUserItem {
  user_id: string;
  email?: string;
  phone?: string;
  wechat_bound?: boolean;
  role: string;
  nickname: string;
  steam32_id: number;
  referral_code: string;
  status: string;
  balance: number;
  frozen: number;
  active_plan?: string;
  sub_expires_at?: string | null;
  created_at: string;
}

export interface AdminCreditAdjustRequest {
  delta: number;
  reason: string;
  idempotency_key?: string;
}

export interface AdminCreditAdjustResult {
  ok: boolean;
  user_id: string;
  balance: number;
  frozen: number;
  ledger_id: number;
}

export type AnalyticsSource = 'web' | 'miniprogram' | 'share';

export type ClientAnalyticsEventName =
  | 'page_view'
  | 'recent_lookup'
  | 'template_preview'
  | 'subscribe_prompt'
  | 'subscribe_accept'
  | 'share_open'
  | 'share_cta_click'
  | 'save_album'
  | 'showcase_open'
  | 'showcase_clone_click'
  | 'promo_redeem'
  | 'poster_download';

export interface AnalyticsEventInput {
  event_name: ClientAnalyticsEventName | string;
  session_key?: string;
  source?: AnalyticsSource | string;
  template_id?: string;
  job_id?: string;
  meta?: Record<string, unknown>;
}

export interface FunnelStep {
  key: string;
  label: string;
  count: number;
  distinct_actors: number;
  step_conversion_rate: number;
  total_conversion_rate: number;
}

export interface TemplatePerfItem {
  template_id: string;
  submits: number;
  done: number;
  share_opens: number;
  paid_orders: number;
}

export interface DailyBucket {
  day: string;
  page_views: number;
  recent_lookups: number;
  job_submits: number;
  job_done: number;
  share_opens: number;
  registers: number;
  paid_orders: number;
}

export interface SourceBreakdownItem {
  source: AnalyticsSource | string;
  events: number;
  distinct_actors: number;
  job_submits: number;
  share_opens: number;
  paid_orders: number;
}

export interface FunnelReport {
  days: number;
  from_day: string;
  to_day: string;
  generated_at: string;
  steps: FunnelStep[];
  templates: TemplatePerfItem[];
  daily: DailyBucket[];
  sources: SourceBreakdownItem[];
}

// ==================== Phase 4 (v0.4) 创作者套件与监测契约 ====================

export interface PreviewRequest {
  steam32_id: number;
  force?: boolean;
}

export interface PreviewClip {
  id: string;
  type: string;
  label: string;
  label_cn: string;
  start_tick: number;
  end_tick: number;
  start_sec: number;
  end_sec: number;
  score: number;
  summary?: string;
  key_events?: PreviewKeyEvent[];
  tags?: string[];
  camera?: CameraPlan;
}

export interface PreviewResponse {
  match_id: number;
  steam32_id: number;
  hero_name: string;
  hero_cn: string;
  kills: number;
  deaths: number;
  assists: number;
  win: boolean;
  match_duration_sec: number;
  has_master_tape: boolean;
  cached: boolean;
  source?: string;
  analysis_id?: string;
  analyzer_version?: string;
  role_profile?: RoleProfile;
  recommended_templates?: TemplateRecommendation[];
  clips: PreviewClip[];
}

export interface BatchEstimateRequest {
  match_id?: number;
  steam32_id?: number;
  template_ids: string[];
  force?: boolean;
  quality?: 'social' | 'high' | string;
  bgm?: string;
  watermark?: boolean | null;
  show_callout?: boolean;
  custom_tag?: string;
  custom_clips?: CustomClipReq[];
  clip_source?: ClipSource | string;
}

export interface BatchCreateJobRequest {
  match_id: number;
  steam32_id: number;
  template_ids: string[];
  force?: boolean;
  quality?: 'social' | 'high' | string;
  bgm?: string;
  watermark?: boolean | null;
  show_callout?: boolean;
  custom_tag?: string;
  custom_clips?: CustomClipReq[];
  clip_source?: ClipSource | string;
}

export interface BatchCreateJobResponse {
  batch_id: string;
  total_cost_credits: number;
  jobs: CreateJobResponse[];
}

export interface BatchEstimateItem {
  template_id: string;
  decision: PolicyDecision;
}

export interface BatchEstimateResponse {
  allowed: boolean;
  denial_code: string;
  denial_message: string;
  total_cost_credits: number;
  available_credits: number;
  sub_quota_used: number;
  sub_quota_remaining: number;
  items: BatchEstimateItem[];
  queue_estimate?: QueueEstimate;
}

export interface CreatorPreset {
  preset_id: string;
  user_id: string;
  name: string;
  template_ids: string[];
  quality: 'social' | 'high' | string;
  bgm: string;
  watermark?: boolean | null;
  show_callout?: boolean;
  custom_tag: string;
  is_default: boolean;
  created_at: string;
  updated_at: string;
}

export interface CreatePresetRequest {
  name: string;
  template_ids: string[];
  quality?: 'social' | 'high' | string;
  bgm?: string;
  watermark?: boolean | null;
  show_callout?: boolean;
  custom_tag?: string;
  is_default?: boolean;
}

export interface PresetsListResponse {
  items: CreatorPreset[];
  max_presets: number;
}

export type PublishPlatformKey = 'douyin' | 'bilibili' | 'wechat';

export interface PlatformCopy {
  platform: PublishPlatformKey | string;
  platform_name: string;
  title: string;
  description: string;
  hashtags: string[];
  full_text: string;
}

export interface PublishKitResponse {
  job_id: string;
  match_id: number;
  hero_cn: string;
  kda: string;
  top_highlight_cn: string;
  cover_url: string;
  poster_url: string;
  share_url: string;
  jianying_eligible: boolean;
  jianying_draft_url: string;
  platforms: {
    douyin: PlatformCopy;
    bilibili: PlatformCopy;
    wechat: PlatformCopy;
  };
}

export interface WatchConfig {
  user_id: string;
  steam32_id: number;
  enabled: boolean;
  min_kills: number;
  notify_wechat: boolean;
  auto_render?: boolean;
  auto_render_daily_limit?: number;
  email_notify?: boolean;
  auto_rendered_today?: number;
  last_seen_match_id: number;
  last_checked_at?: string | number | null;
  created_at: string;
  updated_at: string;
}

export interface UpdateWatchRequest {
  steam32_id: number;
  enabled: boolean;
  min_kills?: number;
  notify_wechat?: boolean;
  auto_render?: boolean;
  auto_render_daily_limit?: number;
  email_notify?: boolean;
}

export interface WatchAlert {
  alert_id: number;
  user_id: string;
  match_id: number;
  steam32_id: number;
  hero_cn: string;
  kills: number;
  deaths: number;
  assists: number;
  win: boolean;
  reason: string;
  status: 'unread' | 'dismissed' | 'rendered' | string;
  auto_job_id?: string;
  created_at: string;
}

export interface WatchStatusResponse {
  watch: WatchConfig | null;
  eligible: boolean;
  unread_count: number;
  watcher_enabled: boolean;
  last_checked_at?: string | number | null;
  bound_steam32_id?: number;
  auto_rendered_today?: number;
}

export interface WatchUpdateResponse {
  ok: boolean;
  watch: WatchConfig;
  eligible: boolean;
  auto_rendered_today?: number;
}

export interface WatchAlertsResponse {
  items: WatchAlert[];
  unread_count: number;
}

export interface WatchCheckNowResponse {
  ok: boolean;
  checked_matches: number;
  new_alerts: WatchAlert[];
  unread_count: number;
}

// ==================== Stage A (v0.7-growth) 增长、活动码、广场与生涯回顾契约 ====================

export type PromoRewardKind = 'credits' | 'trial_sub';

export interface PromoCodeItem {
  id: string;
  code: string;
  reward_kind: PromoRewardKind | string;
  credits_amount: number;
  trial_days: number;
  trial_quota: number;
  max_uses: number;
  used_count: number;
  per_user_limit: number;
  campaign: string;
  status: 'active' | 'disabled' | string;
  expires_at?: string | null;
  note?: string;
  created_at: string;
  updated_at: string;
}

export interface RedeemPromoResponse {
  ok: boolean;
  code: string;
  reward_kind: PromoRewardKind | string;
  credits_granted: number;
  trial_days: number;
  trial_quota: number;
  balance: number;
  subscription: Subscription | null;
  message: string;
}

export interface AdminCreatePromoRequest {
  code?: string;
  prefix?: string;
  count?: number;
  reward_kind: PromoRewardKind | string;
  credits_amount?: number;
  trial_days?: number;
  trial_quota?: number;
  max_uses: number;
  per_user_limit?: number;
  campaign?: string;
  expires_at?: string;
  note?: string;
}

export interface AdminUpdatePromoRequest {
  status: 'active' | 'disabled';
  note?: string;
}

export type ShowcaseSort = 'featured' | 'hot' | 'latest';

export interface ShowcaseItem {
  job_id: string;
  share_token?: string;
  author_nickname?: string;
  template_id: string;
  template_name?: string;
  aspect?: string;
  hero_name?: string;
  hero_cn?: string;
  kills?: number;
  deaths?: number;
  assists?: number;
  win?: boolean;
  top_label_cn?: string;
  top_summary?: string;
  clip_count?: number;
  video_url?: string;
  poster_url?: string;
  cover_url?: string;
  is_featured?: boolean;
  view_count: number;
  like_count: number;
  liked_by_me?: boolean;
  render_options?: {
    bgm?: string;
    quality?: string;
    show_callout?: boolean;
  };
  created_at: string;
}

export interface ShowcaseListResponse {
  items: ShowcaseItem[];
  total: number;
  require_approval: boolean;
}

export interface PublishJobResponse {
  ok: boolean;
  job_id: string;
  is_public: boolean;
  is_featured: boolean;
  pending_review: boolean;
}

export interface ShowcaseLikeResponse {
  ok: boolean;
  job_id: string;
  liked: boolean;
  like_count: number;
}

export interface ShowcaseViewResponse {
  ok: boolean;
  job_id: string;
  view_count: number;
}

export interface AdminFeatureJobResponse {
  ok: boolean;
  job_id: string;
  is_public: boolean;
  is_featured: boolean;
}

export interface RecapTopHero {
  hero_name: string;
  hero_cn: string;
  count: number;
  wins: number;
  avg_kills: number;
}

export interface RecapTopClip {
  job_id: string;
  match_id: number;
  hero_cn: string;
  label_cn: string;
  summary?: string;
  score: number;
  created_at: string;
}

export interface RecapFavoriteTemplate {
  template_id: string;
  count: number;
}

export interface RecapWeeklyTrendItem {
  week: string;
  jobs: number;
}

export interface CreatorRecapResponse {
  days: number;
  total_jobs: number;
  done_jobs: number;
  total_clips: number;
  total_views: number;
  total_likes: number;
  top_heroes: RecapTopHero[];
  top_clips: RecapTopClip[];
  favorite_template?: RecapFavoriteTemplate | null;
  weekly_trend: RecapWeeklyTrendItem[];
}
