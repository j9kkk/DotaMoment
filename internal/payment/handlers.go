package payment

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const (
	maxPaymentJSONBody = 64 << 10
	maxWebhookBody     = 1 << 20
)

// APIError 是统一 JSON 错误响应体（对齐 docs/phase2-spec.md §2.5）。
type APIError struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// Handlers 提供 /api/billing/orders*、沙箱模拟支付与微信支付 V3 回调路由。
type Handlers struct {
	svc        *Service
	idProvider IdentityProvider
}

// NewHandlers 构造支付 HTTP 处理器。
func NewHandlers(svc *Service, idProvider IdentityProvider) *Handlers {
	return &Handlers{
		svc:        svc,
		idProvider: idProvider,
	}
}

// Register 将支付相关端点注册到共享 ServeMux。
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/billing/orders", h.handleCreateOrder)
	mux.HandleFunc("GET /api/billing/orders", h.handleListOrders)
	mux.HandleFunc("GET /api/billing/orders/{order_no}", h.handleGetOrder)
	mux.HandleFunc("POST /api/billing/orders/{order_no}/cancel", h.handleCancelOrder)
	mux.HandleFunc("POST /api/billing/sandbox/pay/{order_no}", h.handleSandboxPay)
	mux.HandleFunc("POST /api/billing/webhooks/wechat", h.handleWeChatWebhook)
}

func (h *Handlers) caller(r *http.Request) CallerInfo {
	if h.idProvider == nil {
		return CallerInfo{}
	}
	return h.idProvider.Caller(r)
}

func (h *Handlers) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	caller := h.caller(r)
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后再创建订单", "UNAUTHORIZED")
		return
	}

	var req struct {
		SKU     string `json:"sku"`
		Channel string `json:"channel"`
	}
	if err := decodeJSONBody(r, maxPaymentJSONBody, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体 JSON 格式错误", "BAD_REQUEST")
		return
	}
	if strings.TrimSpace(req.SKU) == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少商品参数 sku", "BAD_REQUEST")
		return
	}

	order, err := h.svc.CreateOrder(r.Context(), caller, req.SKU, req.Channel)
	if err != nil {
		writePaymentServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, struct {
		Order        *Order             `json:"order"`
		PayURL       string             `json:"pay_url"`
		PrepayParams *JSAPIPrepayParams `json:"prepay_params"`
	}{
		Order:        order,
		PayURL:       order.PayURL,
		PrepayParams: order.PrepayParams,
	})
}

func (h *Handlers) handleListOrders(w http.ResponseWriter, r *http.Request) {
	caller := h.caller(r)
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后查看订单", "UNAUTHORIZED")
		return
	}
	limit := parseQueryInt(r, "limit", 20, 1, 200)
	offset := parseQueryInt(r, "offset", 0, 0, 1_000_000)

	items, total, err := h.svc.ListUserOrders(caller, limit, offset)
	if err != nil {
		writePaymentServiceError(w, err)
		return
	}
	if items == nil {
		items = make([]*Order, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
	})
}

func (h *Handlers) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	caller := h.caller(r)
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后查看订单", "UNAUTHORIZED")
		return
	}
	orderNo := strings.TrimSpace(r.PathValue("order_no"))
	if orderNo == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少订单号", "BAD_REQUEST")
		return
	}
	syncParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sync")))
	syncRemote := syncParam == "1" || syncParam == "true"

	order, err := h.svc.GetOrder(r.Context(), caller, orderNo, syncRemote)
	if err != nil {
		writePaymentServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"order": order,
	})
}

func (h *Handlers) handleCancelOrder(w http.ResponseWriter, r *http.Request) {
	caller := h.caller(r)
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后再取消订单", "UNAUTHORIZED")
		return
	}
	orderNo := strings.TrimSpace(r.PathValue("order_no"))
	if orderNo == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少订单号", "BAD_REQUEST")
		return
	}

	order, err := h.svc.CancelOrder(r.Context(), caller, orderNo)
	if err != nil {
		writePaymentServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"order": order,
	})
}

func (h *Handlers) handleSandboxPay(w http.ResponseWriter, r *http.Request) {
	if h.svc.Provider() != ProviderSandbox {
		writeAPIError(w, http.StatusForbidden, "当前支付通道非沙箱模式，禁止调用模拟支付", "FORBIDDEN")
		return
	}
	caller := h.caller(r)
	if !caller.Authenticated || strings.TrimSpace(caller.UserID) == "" {
		writeAPIError(w, http.StatusUnauthorized, "请先登录后执行模拟支付", "UNAUTHORIZED")
		return
	}
	orderNo := strings.TrimSpace(r.PathValue("order_no"))
	if orderNo == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少订单号", "BAD_REQUEST")
		return
	}

	order, err := h.svc.SandboxPay(r.Context(), caller, orderNo)
	if err != nil {
		writePaymentServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"order": order,
	})
}

func (h *Handlers) handleWeChatWebhook(w http.ResponseWriter, r *http.Request) {
	if h.svc.Provider() != ProviderWeChatV3 {
		writeWeChatWebhookFail(w, http.StatusForbidden, "当前处于沙箱支付模式，拒绝微信支付回调")
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody+1))
	if err != nil {
		writeWeChatWebhookFail(w, http.StatusBadRequest, "读取回调报文失败")
		return
	}
	if len(rawBody) > maxWebhookBody {
		writeWeChatWebhookFail(w, http.StatusRequestEntityTooLarge, "回调报文过大")
		return
	}

	_, err = h.svc.HandleWeChatNotify(r.Context(), r, rawBody)
	if err != nil {
		switch {
		case errors.Is(err, ErrWebhookDisabled):
			writeWeChatWebhookFail(w, http.StatusForbidden, err.Error())
		case errors.Is(err, ErrNotifyUnauthorized):
			writeWeChatWebhookFail(w, http.StatusUnauthorized, err.Error())
		case errors.Is(err, ErrNotifyMismatch),
			errors.Is(err, ErrAmountMismatch),
			errors.Is(err, ErrOrderNotFound),
			errors.Is(err, ErrSKUNotFound),
			errors.Is(err, ErrOrderNotPending):
			writeWeChatWebhookFail(w, http.StatusBadRequest, err.Error())
		default:
			writeWeChatWebhookFail(w, http.StatusInternalServerError, "处理回调失败")
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"code":    "SUCCESS",
		"message": "成功",
	})
}

func writeWeChatWebhookFail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{
		"code":    "FAIL",
		"message": msg,
		"error":   msg,
	})
}

func writePaymentServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrUnauthorized):
		writeAPIError(w, http.StatusUnauthorized, "请先登录", "UNAUTHORIZED")
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrSandboxDisabled), errors.Is(err, ErrWebhookDisabled):
		writeAPIError(w, http.StatusForbidden, err.Error(), "FORBIDDEN")
	case errors.Is(err, ErrOrderNotFound):
		writeAPIError(w, http.StatusNotFound, "订单不存在", "NOT_FOUND")
	case errors.Is(err, ErrSKUNotFound):
		writeAPIError(w, http.StatusBadRequest, "无效的商品 SKU", "INVALID_SKU")
	case errors.Is(err, ErrMissingMPOpenID):
		writeAPIError(w, http.StatusBadRequest, ErrMissingMPOpenID.Error(), "MISSING_MP_OPENID")
	case errors.Is(err, ErrInvalidChannel), errors.Is(err, ErrInvalidArgument), errors.Is(err, ErrAmountMismatch), errors.Is(err, ErrNotifyMismatch):
		writeAPIError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
	case errors.Is(err, ErrInvalidReason):
		writeAPIError(w, http.StatusBadRequest, "退款原因不能为空", "INVALID_REASON")
	case errors.Is(err, ErrOrderAlreadyPaid):
		writeAPIError(w, http.StatusConflict, "订单已支付，无法取消", "ORDER_ALREADY_PAID")
	case errors.Is(err, ErrOrderAlreadyRefunded):
		writeAPIError(w, http.StatusConflict, "订单已退款，无法取消", "ORDER_ALREADY_REFUNDED")
	case errors.Is(err, ErrOrderNotPaid):
		writeAPIError(w, http.StatusConflict, "仅已支付订单支持退款", "ORDER_NOT_PAID")
	case errors.Is(err, ErrOrderNotPending):
		writeAPIError(w, http.StatusConflict, "订单状态不允许支付", "ORDER_NOT_PENDING")
	default:
		writeAPIError(w, http.StatusInternalServerError, "支付服务内部错误", "INTERNAL_ERROR")
	}
}

func decodeJSONBody(r *http.Request, limit int64, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, limit))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func parseQueryInt(r *http.Request, key string, def, minVal, maxVal int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAPIError(w http.ResponseWriter, status int, msg, code string) {
	writeJSON(w, status, APIError{
		Error: msg,
		Code:  code,
	})
}
