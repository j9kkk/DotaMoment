// Package web 内嵌极简单页（GET / 直接返回，无需额外的静态文件服务）。
package web

import (
	_ "embed"
)

//go:embed index.html
var indexHTML []byte

// IndexHTML 返回单页 HTML 内容。
func IndexHTML() []byte { return indexHTML }
