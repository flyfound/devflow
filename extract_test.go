package main

// extract_test.go —— 文件提取的 EOF 容忍与安全检查

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractEOF容忍(t *testing.T) {
	// 闭合围栏缺失（截断场景）也应提取出内容
	text := "=== FILE: main.go ===\n```go\npackage main\n\nfunc A() {}\n" // 无闭合 ```
	files, err := ExtractFiles(text, "/tmp")
	if err != nil {
		t.Fatalf("EOF 容忍提取失败: %v", err)
	}
	if len(files) != 1 || !strings.Contains(files[0].Content, "func A()") {
		t.Fatalf("提取内容不对: %+v", files)
	}
}

func TestExtract多文件与越界拒绝(t *testing.T) {
	text := "=== FILE: a.go ===\n```go\npackage a\n```\n\n=== FILE: ../evil.go ===\n```go\npackage evil\n```\n\n=== FILE: b/c.go ===\n```go\npackage c\n```"
	files, err := ExtractFiles(text, "/tmp")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("应提取 2 个（越界被拒），实际 %d", len(files))
	}
	if files[0].Path != "a.go" || files[1].Path != "b"+string(filepath.Separator)+"c.go" {
		t.Fatalf("路径不符: %+v", files)
	}
}

func TestExtract空输出报错(t *testing.T) {
	if _, err := ExtractFiles("没有任何文件标记", "/tmp"); err == nil {
		t.Fatal("空输出应报错")
	}
}

func TestWriteExtracted落盘(t *testing.T) {
	dir := t.TempDir()
	files := []ExtractedFile{{Path: "x/y.go", Content: "package y\n"}}
	if err := WriteExtracted(files, dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "x", "y.go"))
	if err != nil || !strings.Contains(string(b), "package y") {
		t.Fatalf("落盘失败: %v", err)
	}
}
