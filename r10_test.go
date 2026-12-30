package main

// R10 回归：标记同行挤行防御 + 路径消洗 + 单文件失败不毁整批

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestR10_SameLineMarkers(t *testing.T) {
	dir := t.TempDir()
	// 复现现场：两个 FILE 标记挤在同一行（换行丢失）
	text := "=== FILE: internal/controller/product.go=== FILE: internal/controller/order.go ===\n```go\npackage controller\n```\n"
	files, err := ExtractFiles(text, dir)
	if err != nil {
		t.Fatalf("同行双标记应被 normalizeMarkers 拆行后正常提取: %v", err)
	}
	// 挤行的第一个标记缺结尾 ===（信息不可恢复），防御目标：不炸+能提取的正常提取
	if len(files) != 1 || files[0].Path != "internal/controller/order.go" {
		t.Fatalf("期望提取 1 个（order.go），got %d: %v", len(files), fileNames(files))
	}
	for _, f := range files {
		if strings.Contains(f.Path, "===") {
			t.Fatalf("路径不应含标记串: %q", f.Path)
		}
		for _, ch := range winBadChars {
			if ch == '/' || ch == '\\' {
				continue
			}
			if strings.ContainsRune(f.Path, ch) {
				t.Fatalf("路径含非法字符 %q: %q", ch, f.Path)
			}
		}
	}
}

func fileNames(fs []ExtractedFile) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Path)
	}
	return out
}

func TestR10_SanitizePath(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		want string
	}{
		{"internal/logic/auth.go", true, "internal/logic/auth.go"},
		{"internal/controller/product.go=== FILE: internal", true, "internal/controller/product.go"}, // 截断救回
		{"main.go=== DELETE: x", true, "main.go"},
		{"bad:name.go", false, ""},
		{"a<b.go", false, ""},
		{"", false, ""},
	}
	for _, c := range cases {
		got, ok := sanitizeRelPath(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Fatalf("sanitizeRelPath(%q) = (%q,%v)，期望 (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestR10_WriteSkipNotFatal(t *testing.T) {
	dir := t.TempDir()
	// 制造一个必然失败的路径：非法目录名
	files := []ExtractedFile{
		{Path: "good1.go", Content: "package main"},
		{Path: "sub/bad:name.go", Content: "package main"}, // Windows 非法字符，mkdir 失败
		{Path: "good2.go", Content: "package main"},
	}
	// Linux 上冒号合法——用不可创建的深路径测试跳过逻辑：目录为只读
	ro := filepath.Join(dir, "readonly")
	os.MkdirAll(ro, 0o755)
	os.Chmod(ro, 0o555)
	files[1].Path = "readonly/sub/x.go"
	err := WriteExtracted(files, dir)
	os.Chmod(ro, 0o755)
	if err != nil {
		t.Fatalf("单文件失败不应中断整批: %v", err)
	}
	for _, name := range []string{"good1.go", "good2.go"} {
		if _, serr := os.Stat(filepath.Join(dir, name)); serr != nil {
			t.Fatalf("%s 应已写出（坏文件不拖累好文件）", name)
		}
	}
}

func TestR10_NormalizeCR(t *testing.T) {
	// CRLF 输出（Windows 模型网关）不应破坏标记解析
	dir := t.TempDir()
	text := "=== FILE: main.go ===\r\n```go\r\npackage main\r\n```\r\n"
	files, err := ExtractFiles(text, dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("CRLF 输出应正常提取: %v %v", err, fileNames(files))
	}
}
