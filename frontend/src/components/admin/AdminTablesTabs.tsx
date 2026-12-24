import type { AdminJobItem, AdminUserItem, Order } from '../../types/api';
import {
  ACTIVE_JOB_STATUSES,
  BILLING_STATE_TEXT,
  ORDER_STATUS_TEXT,
  fmtISOTime,
  fmtYuan,
  statusText,
} from '../../utils/format';
import { PAGE_SIZE, PaginationBar, type DangerConfirmAction } from './adminUtils';

export function AdminJobsTab({
  jobs,
  jobsTotal,
  jobsPage,
  jobsLoading,
  jobStatusFilter,
  templateNameMap,
  featuringJobId,
  onFilterChange,
  onPageChange,
  onDangerAction,
  onFeatureJob,
}: {
  jobs: AdminJobItem[];
  jobsTotal: number;
  jobsPage: number;
  jobsLoading: boolean;
  jobStatusFilter: string;
  templateNameMap: Record<string, string>;
  featuringJobId?: string;
  onFilterChange: (nextStatus: string) => void;
  onPageChange: (nextPage: number) => void;
  onDangerAction: (action: DangerConfirmAction) => void;
  onFeatureJob?: (
    job: AdminJobItem,
    patch: { is_featured?: boolean; is_public?: boolean },
  ) => Promise<void>;
}) {
  return (
    <section className="card" data-testid="admin-jobs-panel">
      <div className="card-title">
        <span>全站渲染任务</span>
        <select
          aria-label="按任务状态筛选"
          style={{ width: 160 }}
          value={jobStatusFilter}
          onChange={(e) => onFilterChange(e.target.value)}
        >
          <option value="">全部状态</option>
          <option value="analyzing">分析中</option>
          <option value="ready_to_render">等待渲染</option>
          <option value="rendering">渲染中</option>
          <option value="done">已完成</option>
          <option value="failed">失败</option>
          <option value="cancelled">已终止</option>
        </select>
      </div>
      {jobsLoading && jobs.length === 0 ? (
        <div className="empty">正在加载全站任务…</div>
      ) : jobs.length === 0 ? (
        <div className="empty">暂无符合条件的渲染任务。</div>
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>Job ID</th>
                <th>归属用户</th>
                <th>Match / Steam32</th>
                <th>模板</th>
                <th>优先级</th>
                <th>计费</th>
                <th>执行节点 / 重试</th>
                <th>状态 / 错误</th>
                <th>更新时间</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {jobs.map((j) => {
                const canForceCancel = ACTIVE_JOB_STATUSES.has(j.status);
                return (
                  <tr key={j.job_id}>
                    <td className="mono">{j.job_id}</td>
                    <td className="mono">{j.user_id || '—'}</td>
                    <td className="num">
                      #{j.match_id} / {j.steam32_id}
                    </td>
                    <td>
                      <div>{templateNameMap[j.template_id] || j.template_id}</div>
                      {templateNameMap[j.template_id] && (
                        <div className="field-help mono">{j.template_id}</div>
                      )}
                    </td>
                    <td className="num">{j.priority}</td>
                    <td>
                      {BILLING_STATE_TEXT[j.billing_state] || j.billing_state}
                      {j.cost_credits > 0 ? ` (${j.cost_credits})` : ''}
                    </td>
                    <td>
                      <div className="mono text-xs">{j.worker_id || '—'}</div>
                      <div className="field-help dm-tnum">重试 {j.retry_count ?? 0} 次</div>
                    </td>
                    <td>
                      <div className="flex flex-wrap items-center gap-1">
                        <span className={`status ${j.status}`}>{statusText(j.status)}</span>
                        {j.is_featured && <span className="pill gold">精选</span>}
                        {j.is_public && !j.is_featured && <span className="pill ok">已公开</span>}
                      </div>
                      {((j.view_count ?? 0) > 0 || (j.like_count ?? 0) > 0) && (
                        <div className="field-help dm-tnum">
                          浏览 {j.view_count ?? 0} · 赞 {j.like_count ?? 0}
                        </div>
                      )}
                      {j.error && (
                        <div
                          className="mt-1 max-w-[220px] truncate text-[11px] text-[#ff9390]"
                          title={j.error}
                        >
                          {j.error}
                        </div>
                      )}
                    </td>
                    <td className="num">{fmtISOTime(j.updated_at)}</td>
                    <td>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {canForceCancel && (
                          <button
                            type="button"
                            className="dm-btn secondary sm"
                            onClick={() => onDangerAction({ kind: 'cancel_job', job: j })}
                          >
                            强制终止并退还
                          </button>
                        )}
                        {j.status === 'done' && onFeatureJob && (
                          <>
                            <button
                              type="button"
                              className="dm-btn secondary sm"
                              disabled={featuringJobId === j.job_id}
                              data-testid={`admin-feature-job-${j.job_id}`}
                              onClick={() =>
                                void onFeatureJob(
                                  j,
                                  j.is_featured
                                    ? { is_featured: false }
                                    : { is_featured: true, is_public: true },
                                )
                              }
                            >
                              {j.is_featured ? '取消精选' : '精选'}
                            </button>
                            {(j.is_public || j.is_featured) && (
                              <button
                                type="button"
                                className="dm-btn secondary sm"
                                disabled={featuringJobId === j.job_id}
                                data-testid={`admin-unpublish-job-${j.job_id}`}
                                onClick={() =>
                                  void onFeatureJob(j, { is_public: false, is_featured: false })
                                }
                              >
                                下架广场
                              </button>
                            )}
                          </>
                        )}
                        {!canForceCancel && j.status !== 'done' && '—'}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      <PaginationBar
        page={jobsPage}
        pageSize={PAGE_SIZE}
        total={jobsTotal}
        loading={jobsLoading}
        testId="jobs"
        onPageChange={onPageChange}
      />
    </section>
  );
}

export function AdminOrdersTab({
  orders,
  ordersTotal,
  ordersPage,
  ordersLoading,
  orderStatusFilter,
  onFilterChange,
  onPageChange,
  onDangerAction,
}: {
  orders: Order[];
  ordersTotal: number;
  ordersPage: number;
  ordersLoading: boolean;
  orderStatusFilter: string;
  onFilterChange: (nextStatus: string) => void;
  onPageChange: (nextPage: number) => void;
  onDangerAction: (action: DangerConfirmAction) => void;
}) {
  return (
    <section className="card" data-testid="admin-orders-panel">
      <div className="card-title">
        <span>全站支付订单</span>
        <select
          aria-label="按订单状态筛选"
          style={{ width: 160 }}
          value={orderStatusFilter}
          onChange={(e) => onFilterChange(e.target.value)}
        >
          <option value="">全部状态</option>
          <option value="pending">待支付</option>
          <option value="paid">已支付</option>
          <option value="closed">已关闭</option>
          <option value="refunded">已退款</option>
        </select>
      </div>
      {ordersLoading && orders.length === 0 ? (
        <div className="empty">正在加载订单流水…</div>
      ) : orders.length === 0 ? (
        <div className="empty">暂无符合条件的支付订单。</div>
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>订单号</th>
                <th>用户 ID</th>
                <th>商品</th>
                <th>金额</th>
                <th>通道</th>
                <th>第三方交易号</th>
                <th>状态</th>
                <th>创建时间</th>
                <th>支付时间</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {orders.map((o) => (
                <tr key={o.order_no}>
                  <td className="mono">{o.order_no}</td>
                  <td className="mono">{o.user_id}</td>
                  <td>{o.title}</td>
                  <td className="num">{fmtYuan(o.amount_fen)}</td>
                  <td>
                    {o.provider}/{o.channel}
                  </td>
                  <td className="mono">{o.provider_trade_no || '—'}</td>
                  <td>
                    <span className={`status ${o.status}`}>
                      {ORDER_STATUS_TEXT[o.status] || o.status}
                    </span>
                  </td>
                  <td className="num">{fmtISOTime(o.created_at)}</td>
                  <td className="num">{o.paid_at ? fmtISOTime(o.paid_at) : '—'}</td>
                  <td>
                    {o.status === 'paid' ? (
                      <button
                        type="button"
                        className="dm-btn secondary sm"
                        onClick={() => onDangerAction({ kind: 'refund_order', order: o })}
                      >
                        退款
                      </button>
                    ) : (
                      '—'
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <PaginationBar
        page={ordersPage}
        pageSize={PAGE_SIZE}
        total={ordersTotal}
        loading={ordersLoading}
        testId="orders"
        onPageChange={onPageChange}
      />
    </section>
  );
}

export function AdminUsersTab({
  users,
  usersTotal,
  usersPage,
  usersLoading,
  userQuery,
  currentUserId,
  onQueryChange,
  onPageChange,
  onOpenAdjust,
  onDangerAction,
}: {
  users: AdminUserItem[];
  usersTotal: number;
  usersPage: number;
  usersLoading: boolean;
  userQuery: string;
  currentUserId?: string;
  onQueryChange: (q: string) => void;
  onPageChange: (nextPage: number) => void;
  onOpenAdjust: (u: AdminUserItem) => void;
  onDangerAction: (action: DangerConfirmAction) => void;
}) {
  return (
    <section className="card" data-testid="admin-users-panel">
      <div className="card-title">
        <span>用户列表与积分调账</span>
        <input
          style={{ width: 260 }}
          value={userQuery}
          onChange={(e) => onQueryChange(e.target.value)}
          placeholder="搜索邮箱 / 手机 / user_id / 昵称 / Steam32"
        />
      </div>
      {usersLoading && users.length === 0 ? (
        <div className="empty">正在加载用户列表…</div>
      ) : users.length === 0 ? (
        <div className="empty">暂无匹配的用户记录。</div>
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>主邮箱 / ID</th>
                <th>昵称</th>
                <th>绑定信息</th>
                <th>角色</th>
                <th>Steam32</th>
                <th>可用 / 冻结</th>
                <th>当前会员</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {users.map((u) => (
                <tr key={u.user_id}>
                  <td>
                    {u.email ? (
                      <>
                        <div className="mono">{u.email}</div>
                        <div className="field-help mono">{u.user_id}</div>
                      </>
                    ) : (
                      <span className="mono">{u.user_id}</span>
                    )}
                  </td>
                  <td>{u.nickname || '—'}</td>
                  <td>
                    <div style={{ display: 'flex', gap: 4, flexWrap: 'wrap' }}>
                      {u.wechat_bound && <span className="pill ok">微信</span>}
                      {u.phone && <span className="pill info mono">{u.phone}</span>}
                      {!u.wechat_bound && !u.phone && <span>—</span>}
                    </div>
                  </td>
                  <td>
                    <span className={`pill ${u.role === 'admin' ? 'gold' : 'neutral'}`}>
                      {u.role}
                    </span>{' '}
                    {u.status === 'banned' && <span className="pill danger">已封禁</span>}
                  </td>
                  <td className="num">{u.steam32_id || '—'}</td>
                  <td className="num">
                    {u.role === 'admin' ? (
                      <strong>∞ 无限</strong>
                    ) : (
                      <>
                        <strong>{u.balance}</strong> / {u.frozen}
                      </>
                    )}
                  </td>
                  <td>{u.role === 'admin' ? '管理员全特权' : u.active_plan || '—'}</td>
                  <td>
                    <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                      <button
                        type="button"
                        className="dm-btn secondary sm"
                        onClick={() => onOpenAdjust(u)}
                      >
                        积分调账
                      </button>
                      {u.user_id !== currentUserId && (
                        <>
                          <button
                            type="button"
                            className="dm-btn secondary sm"
                            onClick={() => onDangerAction({ kind: 'role', user: u })}
                          >
                            {u.role === 'admin' ? '撤销管理员' : '设为管理员'}
                          </button>
                          <button
                            type="button"
                            className="dm-btn secondary sm"
                            onClick={() => onDangerAction({ kind: 'status', user: u })}
                          >
                            {u.status === 'banned' ? '解封' : '封禁'}
                          </button>
                        </>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <PaginationBar
        page={usersPage}
        pageSize={PAGE_SIZE}
        total={usersTotal}
        loading={usersLoading}
        testId="users"
        onPageChange={onPageChange}
      />
    </section>
  );
}
