package auth

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	EmailProviderSandbox = "sandbox"
	EmailProviderSMTP    = "smtp"

	defaultSMTPPort    = 465
	defaultSMTPTimeout = 15 * time.Second
)

// EmailSender 抽象邮箱验证码发送通道，支持真实 SMTP 与开发/单测沙箱实现。
type EmailSender interface {
	SendVerificationCode(ctx context.Context, toEmail, purpose, code string, ttl time.Duration) error
	Provider() string // "smtp" | "sandbox"
}

// PlainEmailSender 为可选扩展接口，供赛后高光通知等业务发送纯文本通知邮件。
type PlainEmailSender interface {
	SendPlainEmail(ctx context.Context, toEmail, subject, body string) error
}

// NewEmailSender 根据配置构造邮件发送器：
// 当 EMAIL_PROVIDER=="smtp"，或配置了 SMTP_HOST 且 EMAIL_PROVIDER!="sandbox" 时返回 SMTPSender，
// 否则返回 SandboxSender。
func NewEmailSender(cfg Config) EmailSender {
	provider := strings.ToLower(strings.TrimSpace(cfg.EmailProvider))
	host := strings.TrimSpace(cfg.SMTPHost)
	if provider == EmailProviderSMTP || (host != "" && provider != EmailProviderSandbox) {
		return NewSMTPSender(host, cfg.SMTPPort, cfg.SMTPUsername, cfg.SMTPPassword, cfg.SMTPFrom)
	}
	return NewSandboxSender()
}

// SMTPSender 使用纯 Go 标准库 net/smtp + crypto/tls 发送 UTF-8 RFC 5322 验证码邮件，
// 支持 465 端口隐式 TLS 与 587 等端口 STARTTLS。
type SMTPSender struct {
	host     string
	port     int
	username string
	password string
	from     string
	timeout  time.Duration
}

// NewSMTPSender 构造 SMTP 邮件发送器。
func NewSMTPSender(host string, port int, username, password, from string) *SMTPSender {
	host = strings.TrimSpace(host)
	username = strings.TrimSpace(username)
	from = strings.TrimSpace(from)
	if port <= 0 {
		port = defaultSMTPPort
	}
	if from == "" {
		from = username
	}
	return &SMTPSender{
		host:     host,
		port:     port,
		username: username,
		password: password,
		from:     from,
		timeout:  defaultSMTPTimeout,
	}
}

// Provider 返回发送器类型标识 "smtp"。
func (s *SMTPSender) Provider() string {
	return EmailProviderSMTP
}

// SendVerificationCode 通过 SMTP 发送中文 UTF-8 验证码邮件。
func (s *SMTPSender) SendVerificationCode(ctx context.Context, toEmail, purpose, code string, ttl time.Duration) error {
	subject, body := buildVerificationEmailContent(purpose, code, ttl)
	return s.SendPlainEmail(ctx, toEmail, subject, body)
}

// SendPlainEmail 通过 SMTP 发送中文 UTF-8 纯文本通知邮件。
func (s *SMTPSender) SendPlainEmail(ctx context.Context, toEmail, subject, body string) error {
	if s.host == "" {
		return errors.New("auth mailer: SMTP_HOST is not configured")
	}
	if s.from == "" {
		return errors.New("auth mailer: SMTP_FROM is not configured")
	}
	toEmail = sanitizeHeaderValue(toEmail)
	if toEmail == "" {
		return errors.New("auth mailer: recipient email is empty")
	}
	fromHeader := sanitizeHeaderValue(s.from)
	envelopeFrom := fromHeader
	if parsed, err := mail.ParseAddress(fromHeader); err == nil && parsed != nil && strings.TrimSpace(parsed.Address) != "" {
		envelopeFrom = strings.TrimSpace(parsed.Address)
	}

	rawMsg := buildRFC5322Message(fromHeader, toEmail, subject, body, time.Now().UTC())

	timeout := s.timeout
	if timeout <= 0 {
		timeout = defaultSMTPTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	addr := net.JoinHostPort(s.host, strconv.Itoa(s.port))
	dialer := &net.Dialer{Timeout: timeout}
	rawConn, err := dialer.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("auth mailer: dial %s: %w", addr, err)
	}

	deadline := time.Now().Add(timeout)
	if dl, ok := dialCtx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = rawConn.SetDeadline(deadline)

	tlsCfg := &tls.Config{
		ServerName: s.host,
		MinVersion: tls.VersionTLS12,
	}

	var client *smtp.Client
	if s.port == 465 {
		tlsConn := tls.Client(rawConn, tlsCfg)
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			_ = rawConn.Close()
			return fmt.Errorf("auth mailer: tls handshake: %w", err)
		}
		client, err = smtp.NewClient(tlsConn, s.host)
		if err != nil {
			_ = tlsConn.Close()
			return fmt.Errorf("auth mailer: smtp client: %w", err)
		}
	} else {
		client, err = smtp.NewClient(rawConn, s.host)
		if err != nil {
			_ = rawConn.Close()
			return fmt.Errorf("auth mailer: smtp client: %w", err)
		}
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				_ = client.Close()
				return fmt.Errorf("auth mailer: starttls: %w", err)
			}
		}
	}
	defer func() {
		_ = client.Close()
	}()

	if s.username != "" {
		smtpAuth := smtp.PlainAuth("", s.username, s.password, s.host)
		if err := client.Auth(smtpAuth); err != nil {
			return fmt.Errorf("auth mailer: smtp auth: %w", err)
		}
	}
	if err := client.Mail(envelopeFrom); err != nil {
		return fmt.Errorf("auth mailer: mail from: %w", err)
	}
	if err := client.Rcpt(toEmail); err != nil {
		return fmt.Errorf("auth mailer: rcpt to: %w", err)
	}
	wc, err := client.Data()
	if err != nil {
		return fmt.Errorf("auth mailer: data cmd: %w", err)
	}
	if _, err := wc.Write([]byte(rawMsg)); err != nil {
		_ = wc.Close()
		return fmt.Errorf("auth mailer: write body: %w", err)
	}
	if err := wc.Close(); err != nil {
		return fmt.Errorf("auth mailer: close data: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("auth mailer: quit: %w", err)
	}
	return nil
}

// SandboxMessage 记录沙箱模式下最近发送的一封验证码邮件（供单测与联调读取）。
type SandboxMessage struct {
	Email   string
	Purpose string
	Code    string
	TTL     time.Duration
	SentAt  time.Time
}

// SandboxSender 在本地开发与单测模式下打印日志并在内存中记录最近发送的验证码。
type SandboxSender struct {
	mu      sync.RWMutex
	lastMap map[string]SandboxMessage
	count   int
}

// NewSandboxSender 构造线程安全的沙箱邮件发送器。
func NewSandboxSender() *SandboxSender {
	return &SandboxSender{
		lastMap: make(map[string]SandboxMessage),
	}
}

// Provider 返回发送器类型标识 "sandbox"。
func (s *SandboxSender) Provider() string {
	return EmailProviderSandbox
}

// SendVerificationCode 记录验证码至内存并打印结构化日志。
func (s *SandboxSender) SendVerificationCode(ctx context.Context, toEmail, purpose, code string, ttl time.Duration) error {
	normEmail := strings.ToLower(strings.TrimSpace(toEmail))
	purpose = strings.TrimSpace(purpose)
	key := purpose + ":" + normEmail

	s.mu.Lock()
	s.lastMap[key] = SandboxMessage{
		Email:   normEmail,
		Purpose: purpose,
		Code:    code,
		TTL:     ttl,
		SentAt:  time.Now().UTC(),
	}
	s.count++
	s.mu.Unlock()

	slog.Info("auth email sandbox verification code",
		"email", normEmail,
		"purpose", purpose,
		"code", code,
		"ttl_sec", int(ttl.Seconds()),
	)
	return nil
}

// SendPlainEmail 在沙箱模式下记录通知邮件并打印结构化日志。
func (s *SandboxSender) SendPlainEmail(ctx context.Context, toEmail, subject, body string) error {
	normEmail := strings.ToLower(strings.TrimSpace(toEmail))
	key := "plain:" + normEmail
	s.mu.Lock()
	s.lastMap[key] = SandboxMessage{
		Email:   normEmail,
		Purpose: "plain",
		Code:    strings.TrimSpace(subject),
		SentAt:  time.Now().UTC(),
	}
	s.count++
	s.mu.Unlock()
	slog.Info("auth email sandbox plain message", "email", normEmail, "subject", strings.TrimSpace(subject))
	return nil
}

// LastCode 返回指定邮箱与用途最近一次通过沙箱发送的验证码（单测辅助方法）。
func (s *SandboxSender) LastCode(email, purpose string) (string, bool) {
	key := strings.TrimSpace(purpose) + ":" + strings.ToLower(strings.TrimSpace(email))
	s.mu.RLock()
	defer s.mu.RUnlock()
	msg, ok := s.lastMap[key]
	if !ok {
		return "", false
	}
	return msg.Code, true
}

// SentCount 返回沙箱发送器累计发送的邮件总数（单测辅助方法）。
func (s *SandboxSender) SentCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.count
}

func buildVerificationEmailContent(purpose, code string, ttl time.Duration) (subject, body string) {
	minutes := int(ttl.Minutes())
	if minutes <= 0 {
		minutes = 10
	}
	switch purpose {
	case VerifyPurposeRegister:
		subject = "【Dota Moment】注册邮箱验证码"
		body = fmt.Sprintf(
			"您好，\r\n\r\n您正在注册 Dota Moment 账号，本次邮箱验证码为：%s\r\n\r\n验证码 %d 分钟内有效，请勿泄露给他人。如非本人操作，请忽略此邮件。\r\n\r\n—— Dota Moment 团队\r\n",
			code, minutes,
		)
	case VerifyPurposeResetPassword:
		subject = "【Dota Moment】重置密码验证码"
		body = fmt.Sprintf(
			"您好，\r\n\r\n您正在重置 Dota Moment 登录密码，本次验证码为：%s\r\n\r\n验证码 %d 分钟内有效，重置成功后所有已登录设备将自动下线。如非本人操作，请忽略此邮件并及时检查账号安全。\r\n\r\n—— Dota Moment 团队\r\n",
			code, minutes,
		)
	case VerifyPurposeBindEmail:
		subject = "【Dota Moment】绑定邮箱验证码"
		body = fmt.Sprintf(
			"您好，\r\n\r\n您正在绑定或更换 Dota Moment 主邮箱，本次验证码为：%s\r\n\r\n验证码 %d 分钟内有效，请勿泄露给他人。如非本人操作，请忽略此邮件。\r\n\r\n—— Dota Moment 团队\r\n",
			code, minutes,
		)
	default:
		subject = "【Dota Moment】邮箱验证码"
		body = fmt.Sprintf(
			"您好，\r\n\r\n您的 Dota Moment 邮箱验证码为：%s\r\n\r\n验证码 %d 分钟内有效，请勿泄露给他人。\r\n\r\n—— Dota Moment 团队\r\n",
			code, minutes,
		)
	}
	return subject, body
}

func buildRFC5322Message(from, to, subject, body string, now time.Time) string {
	encodedSubject := mime.BEncoding.Encode("utf-8", sanitizeHeaderValue(subject))
	var b strings.Builder
	b.WriteString("From: ")
	b.WriteString(sanitizeHeaderValue(from))
	b.WriteString("\r\nTo: ")
	b.WriteString(sanitizeHeaderValue(to))
	b.WriteString("\r\nSubject: ")
	b.WriteString(encodedSubject)
	b.WriteString("\r\nDate: ")
	b.WriteString(now.UTC().Format(time.RFC1123Z))
	b.WriteString("\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(body)
	return b.String()
}

func sanitizeHeaderValue(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	return s
}
