package payment

import (
	"context"
	"fmt"
	"net/http"
)

// SandboxGateway 是零外部依赖的本地/预发模拟支付通道（PAYMENT_PROVIDER=sandbox）。
type SandboxGateway struct{}

// NewSandboxGateway 构造沙箱支付网关。
func NewSandboxGateway() *SandboxGateway {
	return &SandboxGateway{}
}

// Name 返回网关名称 "sandbox"。
func (g *SandboxGateway) Name() string {
	return ProviderSandbox
}

// CreatePrepay 生成沙箱收银台跳转链接（channel 规范化为 "sandbox"）。
func (g *SandboxGateway) CreatePrepay(_ context.Context, req PrepayRequest) (*PrepayResult, error) {
	if req.OrderNo == "" {
		return nil, fmt.Errorf("%w: empty order_no", ErrInvalidArgument)
	}
	return &PrepayResult{
		Channel: ChannelSandbox,
		PayURL:  "/billing?sandbox_order=" + req.OrderNo,
	}, nil
}

// VerifyAndParseNotify 在沙箱模式下拒绝一切微信支付回调（由 HTTP 层映射为 403）。
func (g *SandboxGateway) VerifyAndParseNotify(_ *http.Request, _ []byte) (*NotifyEvent, error) {
	return nil, ErrWebhookDisabled
}

// QueryOrder 在沙箱模式下返回未支付状态，供后台对账器在订单过期后关闭未支付沙箱订单。
func (g *SandboxGateway) QueryOrder(_ context.Context, orderNo string) (*QueryOrderResult, error) {
	return &QueryOrderResult{
		OrderNo:    orderNo,
		TradeState: "NOTPAY",
	}, nil
}
