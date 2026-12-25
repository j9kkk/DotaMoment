/**
 * Frozen REST/JSON contract types aligned 100% with DotaMoment backend & frontend/src/types/api.ts.
 */

export type APIErrorCode =
  | 'CONTENT_UNSAFE'
  | 'FEATURE_REQUIRES_LOGIN'
  | 'GUEST_QUOTA_EXCEEDED'
  | 'INSUFFICIENT_CREDITS'
  | 'SUBSCRIPTION_REQUIRED'
  | 'PRESET_LIMIT_EXCEEDED'
  | 'JOB_NOT_DONE'
  | 'WATCH_NOT_CONFIGURED'
  | 'WATCHER_DISABLED'
  | 'STEAM_BIND_REQUIRED'
  | 'ORDER_ALREADY_PAID'
  | 'ORDER_ALREADY_REFUNDED'
  | 'RATE_LIMITED'
  | 'FORBIDDEN'
  | 'UNAUTHORIZED'
  | 'NOT_FOUND'
  | 'BAD_REQUEST'
  | 'MISSING_MP_OPENID'
  | 'MISSING_TEMPLATE_ID'
  | 'JOB_ALREADY_TERMINAL'
  | 'INVALID_EVENT'
  | 'META_TOO_LARGE'
  | 'REFERRAL_NOT_FOUND'
  | 'SELF_REFERRAL'
  | 'ALREADY_REFERRED'
  | 'USER_BANNED'
  | 'SESSION_EXPIRED'
  | 'WECHAT_ALREADY_BOUND'
  | 'INVALID_CREDENTIALS'
  | 'LOGIN_LOCKED'
  | 'PROMO_NOT_FOUND'
  | 'PROMO_DISABLED'
  | 'PROMO_EXPIRED'
  | 'PROMO_EXHAUSTED'
  | 'PROMO_ALREADY_REDEEMED'
  | string;

export interface APIErrorPayload {
  error: string;
  code?: APIErrorCode;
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
  notify_provider?: 'sandbox' | 'wechat' | string;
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
  plan_code: 'creator_monthly' | 'creator_quarterly' | 'creator_trial' | string;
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

export interface WeChatMPLoginRequest {
  code: string;
  nickname?: string;
  avatar_url?: string;
  referral_code?: string;
}

export interface WeChatMPLoginResponse {
  token: string;
  expires_at: string;
  user: User;
  is_new_user?: boolean;
}

export interface BindMiniprogramRequest {
  code: string;
  nickname?: string;
  avatar_url?: string;
}

export interface BindMiniprogramResponse {
  ok: boolean;
  user: User;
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

export interface ReferralStats {
  invited_count: number;
  rewarded_count: number;
  total_earned_credits: number;
}

export interface ReferralMilestone {
  key: string;
  target_count: number;
  reward_kind: string;
  reward_value: number;
  reward_label: string;
  unlocked: boolean;
  unlocked_at?: string;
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
  name: string;
  description: string;
  aspect: '16:9' | '9:16' | string;
  width: number;
  height: number;
  fps: number;
  is_default: boolean;
  tags?: string[];
  tier?: 'free' | 'premium' | string;
  status?: 'active' | 'beta' | 'hidden' | string;
  template_hash?: string;
  has_sample?: boolean;
  sample_url?: string;
  poster_url?: string;
  default_bgm?: string;
  is_premium?: boolean;
  extra_credits?: number;
  editing_mode?: string;
  editing_preset?: string;
  is_montage?: boolean;
  callout_enabled?: boolean;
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

export interface TemplatesResponse {
  default_template_id: string;
  templates: Template[];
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

export interface Highlights {
  match_id: number;
  steam32_id: number;
  player_slot: number;
  hero_name: string;
  hero_cn?: string;
  kills?: number;
  deaths?: number;
  assists?: number;
  win?: boolean;
  match_duration_sec?: number;
  tick_rate: number;
  replay_url: string;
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

export interface SubscribeJobRequest {
  template_id?: string;
  page_path?: string;
  mock_openid?: string;
}

export interface SubscribeJobResponse {
  ok: boolean;
  subscription_id: number;
  job_id: string;
  template_id: string;
  page_path: string;
  status: string;
  provider: string;
}

export interface CancelJobResponse {
  ok: boolean;
  job_id: string;
  status: string;
  billing_state?: BillingState | string;
  refunded?: boolean;
  job?: Job;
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

export interface CancelOrderResponse {
  ok?: boolean;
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

export type AnalyticsSource = 'web' | 'miniprogram' | 'share';

export type AnalyticsClientEventName =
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
  event_name: AnalyticsClientEventName;
  session_key?: string;
  source?: AnalyticsSource;
  template_id?: string;
  job_id?: string;
  meta?: Record<string, unknown>;
}

export interface AnalyticsEventsResponse {
  ok: boolean;
  accepted: number;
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
  bound_steam32_id?: number;
  auto_rendered_today?: number;
  last_checked_at?: string | number | null;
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

// ==================== Stage A (v0.7-growth) 商业化增长、广场与高光生涯契约 ====================

export type PromoRewardKind = 'credits' | 'trial_sub' | string;

export interface RedeemPromoRequest {
  code: string;
}

export interface RedeemPromoResponse {
  ok: boolean;
  code: string;
  reward_kind: PromoRewardKind;
  credits_granted: number;
  trial_days: number;
  trial_quota: number;
  balance: number;
  subscription: Subscription | null;
  message: string;
}

export interface PublishJobRequest {
  is_public: boolean;
}

export interface PublishJobResponse {
  ok: boolean;
  job_id: string;
  is_public: boolean;
  is_featured: boolean;
  pending_review: boolean;
}

export type ShowcaseSort = 'featured' | 'hot' | 'latest';

export interface ShowcaseItem {
  job_id: string;
  share_token: string;
  author_nickname: string;
  template_id: string;
  template_name: string;
  aspect: '16:9' | '9:16' | string;
  hero_name: string;
  hero_cn: string;
  kills: number;
  deaths: number;
  assists: number;
  win?: boolean;
  top_label_cn: string;
  top_summary?: string;
  clip_count: number;
  video_url: string;
  poster_url: string;
  cover_url: string;
  is_featured: boolean;
  view_count: number;
  like_count: number;
  liked_by_me: boolean;
  render_options?: Pick<RenderOptions, 'bgm' | 'quality' | 'show_callout'>;
  created_at: string;
}

export interface ShowcaseListParams {
  sort?: ShowcaseSort;
  aspect?: string;
  hero?: string;
  limit?: number;
  offset?: number;
}

export interface ShowcaseListResponse {
  items: ShowcaseItem[];
  total: number;
  require_approval: boolean;
}

export interface ToggleShowcaseLikeRequest {
  like?: boolean;
}

export interface ToggleShowcaseLikeResponse {
  ok: boolean;
  job_id: string;
  liked: boolean;
  like_count: number;
}

export interface RecordShowcaseViewResponse {
  ok: boolean;
  job_id: string;
  view_count: number;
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

export interface RecapWeeklyPoint {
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
  weekly_trend: RecapWeeklyPoint[];
}
