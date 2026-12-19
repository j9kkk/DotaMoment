// Package web 内嵌经典单页 HTML 与 Vite + React SPA 构建产物。
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html
var indexHTML []byte

//go:embed all:dist
var distEmbed embed.FS

// IndexHTML 返回经典单页 HTML（保持向后兼容与既有单测契约）。
func IndexHTML() []byte { return indexHTML }

// DistFS 返回 Vite 构建产物子文件系统（仅当 dist/index.html 存在且非空时 ok=true）。
func DistFS() (fs.FS, bool) {
	sub, err := fs.Sub(distEmbed, "dist")
	if err != nil {
		return nil, false
	}
	data, err := fs.ReadFile(sub, "index.html")
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return sub, true
}

// SPAIndexHTML 优先返回 React SPA 的 dist/index.html，未构建时优雅回退至经典 index.html。
func SPAIndexHTML() []byte {
	if sub, ok := DistFS(); ok {
		if data, err := fs.ReadFile(sub, "index.html"); err == nil && len(data) > 0 {
			return data
		}
	}
	return indexHTML
}
