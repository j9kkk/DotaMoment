package web_test

import (
	"bytes"
	"io/fs"
	"strings"
	"testing"

	"github.com/j9kkk/dotamoment/web"
)

func TestIndexHTMLPreservesClassicSinglePage(t *testing.T) {
	raw := web.IndexHTML()
	if len(raw) == 0 {
		t.Fatal("web.IndexHTML() returned empty content")
	}
	s := string(raw)
	for _, want := range []string{"DotaMoment", `id="force"`, "let notice = '';", "let loadError = '';"} {
		if !strings.Contains(s, want) {
			t.Errorf("web.IndexHTML() missing expected substring %q", want)
		}
	}
}

func TestDistFSAndSPAIndexHTML(t *testing.T) {
	fsys, ok := web.DistFS()
	if !ok || fsys == nil {
		// D-13: web/dist/* build artifacts are not committed to git (only .keep is tracked).
		// Without a local frontend build, SPAIndexHTML must gracefully fall back to classic IndexHTML.
		if !bytes.Equal(web.SPAIndexHTML(), web.IndexHTML()) {
			t.Errorf("web.SPAIndexHTML() must fall back to web.IndexHTML() when dist/index.html is absent")
		}
		return
	}

	// 验证 all:dist 嵌入包含点文件 .keep
	if _, err := fs.Stat(fsys, ".keep"); err != nil {
		t.Errorf("expected web/dist/.keep embedded via all:dist: %v", err)
	}

	distIndex, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		t.Fatalf("failed reading dist/index.html: %v", err)
	}
	if !strings.Contains(string(distIndex), `<div id="root"></div>`) {
		t.Errorf("dist/index.html missing React root mount element")
	}
	if !strings.Contains(string(distIndex), "DotaMoment") {
		t.Errorf("dist/index.html missing DotaMoment title")
	}

	// 验证存在打包后的 JS 与 CSS 资源
	assets, err := fs.ReadDir(fsys, "assets")
	if err != nil {
		t.Fatalf("failed reading dist/assets: %v", err)
	}
	var hasJS, hasCSS bool
	for _, entry := range assets {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(entry.Name(), ".js") {
			hasJS = true
		}
		if strings.HasSuffix(entry.Name(), ".css") {
			hasCSS = true
		}
	}
	if !hasJS || !hasCSS {
		t.Errorf("expected both .js and .css assets in dist/assets, got hasJS=%v hasCSS=%v", hasJS, hasCSS)
	}

	spaHTML := web.SPAIndexHTML()
	if !bytes.Equal(spaHTML, distIndex) {
		t.Errorf("web.SPAIndexHTML() did not match dist/index.html")
	}
}
