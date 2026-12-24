// Package storage 提供成片与封面帧的媒体存储抽象（默认本地目录 + 零依赖 AWS SigV4 S3 兼容后端）。
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// BackendLocal 表示使用本地文件系统存储。
	BackendLocal = "local"
	// BackendS3 表示使用 S3 兼容对象存储（AWS S3 / 阿里云 OSS / 腾讯云 COS / R2 / MinIO）。
	BackendS3 = "s3"

	// DefaultPresignTTL 是 S3 预签名 URL 的默认有效期（1 小时）。
	DefaultPresignTTL = time.Hour
)

// ErrInvalidKey 表示存储对象 key 非法（空、绝对路径、含路径穿越片段等）。
var ErrInvalidKey = errors.New("invalid storage key")

// Provider 定义控制面媒体对象存储接口。
type Provider interface {
	Name() string // "local" | "s3"
	// Put 上传文件到指定逻辑 key（如 "outputs/<job_id>.mp4"、"outputs/<job_id>.jpg"）。
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	// Delete 幂等删除指定 key（不存在视为 nil）。
	Delete(ctx context.Context, key string) error
	// PublicURL 返回可直接对外访问的 URL：
	//   - local 模式返回空串（由控制面本地路径 /api/jobs/{id}/video 直接服务）；
	//   - s3 模式优先拼接 CDN/自定义域名（若配置公开读），否则生成 AWS SigV4 预签名 GET URL。
	PublicURL(key string, ttl time.Duration) (string, error)
}

// MasterPresigner 是可选的对象存储预签名扩展接口（供跨节点母带直传/直拉使用）。
type MasterPresigner interface {
	PresignPut(key, contentType string, ttl time.Duration) (string, error)
	PresignGet(key string, ttl time.Duration) (string, error)
}

// Config 是存储子系统的完整装配配置。
type Config struct {
	Backend       string
	KeepLocalCopy bool
	PresignTTL    time.Duration
	S3            S3Config
}

// HasStaticPublicURL 报告当前配置是否启用了无需预签名的固定公开/CDN 域名。
func (c Config) HasStaticPublicURL() bool {
	return strings.EqualFold(strings.TrimSpace(c.Backend), BackendS3) &&
		strings.TrimSpace(c.S3.PublicBaseURL) != ""
}

// S3Config 是 S3v4 兼容对象存储后端配置。
type S3Config struct {
	Endpoint        string
	Region          string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
	KeyPrefix       string
	PathStyle       bool
	PublicBaseURL   string
	PresignTTL      time.Duration
	HTTPClient      *http.Client
}

// ConfigFromEnv 从环境变量读取存储配置；未配置时安全回退到本地模式。
func ConfigFromEnv() Config {
	backend := strings.ToLower(strings.TrimSpace(os.Getenv("STORAGE_BACKEND")))
	if backend == "" {
		backend = BackendLocal
	}

	presignTTL := DefaultPresignTTL
	if raw := strings.TrimSpace(os.Getenv("S3_PRESIGN_TTL_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec > 0 {
			presignTTL = time.Duration(sec) * time.Second
		}
	}

	return Config{
		Backend:       backend,
		KeepLocalCopy: parseBoolEnv(os.Getenv("STORAGE_KEEP_LOCAL_COPY")),
		PresignTTL:    presignTTL,
		S3: S3Config{
			Endpoint:        strings.TrimSpace(os.Getenv("S3_ENDPOINT")),
			Region:          strings.TrimSpace(os.Getenv("S3_REGION")),
			Bucket:          strings.TrimSpace(os.Getenv("S3_BUCKET")),
			AccessKeyID:     strings.TrimSpace(os.Getenv("S3_ACCESS_KEY_ID")),
			SecretAccessKey: strings.TrimSpace(os.Getenv("S3_SECRET_ACCESS_KEY")),
			KeyPrefix:       strings.TrimSpace(os.Getenv("S3_KEY_PREFIX")),
			PathStyle:       parseBoolEnv(os.Getenv("S3_PATH_STYLE")),
			PublicBaseURL:   strings.TrimSpace(os.Getenv("S3_PUBLIC_BASE_URL")),
			PresignTTL:      presignTTL,
		},
	}
}

// NewFromConfig 根据 Config 构造对应的 Provider 实现。
func NewFromConfig(cfg Config, localOutputsDir string) (Provider, error) {
	backend := strings.ToLower(strings.TrimSpace(cfg.Backend))
	switch backend {
	case "", BackendLocal:
		return NewLocal(localOutputsDir), nil
	case BackendS3:
		s3cfg := cfg.S3
		if s3cfg.PresignTTL <= 0 && cfg.PresignTTL > 0 {
			s3cfg.PresignTTL = cfg.PresignTTL
		}
		return NewS3(s3cfg)
	default:
		return nil, fmt.Errorf("unsupported storage backend %q", cfg.Backend)
	}
}

func parseBoolEnv(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// validateKey 校验逻辑对象 key，严格拒绝空值、绝对路径、反斜杠、NUL 字节以及 "."/".." 穿越片段。
func validateKey(key string) (string, error) {
	if key == "" || strings.TrimSpace(key) == "" {
		return "", fmt.Errorf("%w: empty key", ErrInvalidKey)
	}
	if strings.ContainsRune(key, '\x00') || strings.ContainsRune(key, '\\') {
		return "", fmt.Errorf("%w: illegal character in key %q", ErrInvalidKey, key)
	}
	if strings.HasPrefix(key, "/") {
		return "", fmt.Errorf("%w: leading slash not allowed in key %q", ErrInvalidKey, key)
	}
	parts := strings.Split(key, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: invalid path segment in key %q", ErrInvalidKey, key)
		}
	}
	return key, nil
}
