package obs

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

// ParseLevel 将日志级别字符串解析为 slog.Level（非法或空值回退为 INFO）。
func ParseLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// NewLogger 按指定格式（"text" | "json"）与级别构造 slog.Logger。
func NewLogger(w io.Writer, format, level string) *slog.Logger {
	if w == nil {
		w = os.Stderr
	}
	opts := &slog.HandlerOptions{
		Level: ParseLevel(level),
	}
	var handler slog.Handler
	if strings.EqualFold(strings.TrimSpace(format), "json") {
		handler = slog.NewJSONHandler(w, opts)
	} else {
		handler = slog.NewTextHandler(w, opts)
	}
	return slog.New(handler)
}

// InitLoggerFromEnv 读取 LOG_FORMAT（text|json）与 LOG_LEVEL（debug|info|warn|error）
// 初始化结构化日志并设置为全局 slog.Default()。
func InitLoggerFromEnv() *slog.Logger {
	logger := NewLogger(os.Stderr, os.Getenv("LOG_FORMAT"), os.Getenv("LOG_LEVEL"))
	slog.SetDefault(logger)
	return logger
}
