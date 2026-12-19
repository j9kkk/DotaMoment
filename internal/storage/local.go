package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LocalProvider 将对象写入本地 outputsDir 目录，默认零配置可用。
type LocalProvider struct {
	outputsDir string
}

var _ Provider = (*LocalProvider)(nil)

// NewLocal 构造本地存储 Provider。
func NewLocal(outputsDir string) *LocalProvider {
	return &LocalProvider{
		outputsDir: filepath.Clean(outputsDir),
	}
}

// Name 返回 "local"。
func (p *LocalProvider) Name() string { return BackendLocal }

// Path 返回逻辑 key 对应的本地绝对/相对落盘路径（带路径穿越校验）。
func (p *LocalProvider) Path(key string) (string, error) {
	return p.resolvePath(key)
}

// Put 将内容原子写入 outputsDir 下对应 key 路径。
func (p *LocalProvider) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil {
		return errors.New("storage local put: nil reader")
	}
	dst, err := p.resolvePath(key)
	if err != nil {
		return err
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("storage local mkdir %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".put-*.part")
	if err != nil {
		return fmt.Errorf("storage local create temp: %w", err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, &ctxReader{ctx: ctx, r: r}); err != nil {
		return fmt.Errorf("storage local write %q: %w", key, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("storage local close temp: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return fmt.Errorf("storage local chmod temp: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return fmt.Errorf("storage local rename to %q: %w", dst, err)
	}
	committed = true
	return nil
}

// Delete 幂等删除指定 key 对应的本地文件；文件不存在视为成功。
func (p *LocalProvider) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dst, err := p.resolvePath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("storage local delete %q: %w", key, err)
	}
	return nil
}

// PublicURL 在本地模式下返回空串，由控制面 /api/jobs/{id}/video 或 /poster 直接提供服务。
func (p *LocalProvider) PublicURL(key string, ttl time.Duration) (string, error) {
	if _, err := validateKey(key); err != nil {
		return "", err
	}
	return "", nil
}

func (p *LocalProvider) resolvePath(key string) (string, error) {
	if strings.TrimSpace(p.outputsDir) == "" {
		return "", errors.New("storage local: outputsDir is empty")
	}
	cleanKey, err := validateKey(key)
	if err != nil {
		return "", err
	}
	// 逻辑 key 通常形如 "outputs/<job_id>.mp4"，而 outputsDir 已指向 data/outputs；
	// 剥离单层 "outputs/" 前缀即可与 Store.VideoPath / Store.PosterPath 精确对齐。
	rel := strings.TrimPrefix(cleanKey, "outputs/")
	if rel == "" {
		return "", fmt.Errorf("%w: empty relative path for key %q", ErrInvalidKey, key)
	}

	base := filepath.Clean(p.outputsDir)
	full := filepath.Join(base, filepath.FromSlash(rel))

	checkRel, err := filepath.Rel(base, full)
	if err != nil || checkRel == "." || checkRel == ".." || strings.HasPrefix(checkRel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("%w: key %q escapes outputs directory", ErrInvalidKey, key)
	}
	return full, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
