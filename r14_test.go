package main

// R14 回归：README.md markdown 嵌套围栏/伪标记不再破坏提取

import (
	"strings"
	"testing"
)

const r14Doc = "=== FILE: README.md ===\n" +
	"```markdown\n" +
	"# 启动说明\n\n" +
	"## 后端\n\n```bash\ngo run .\n```\n\n" +
	"## 数据初始化\n\n```\nmysql < schema.sql\n```\n\n" +
	"## 文件清单示例\n\n```go\n=== FILE: internal/controller/order.go ===\n```go\npackage demo // 伪标记示例\n```\n```\n\n" +
	"以上是示例。\n" +
	"```\n" +
	"=== FILE: internal/controller/order.go ===\n" +
	"```go\n" +
	"package controller\n\nvar OrderReal = true\n" +
	"```\n" +
	"=== FILE: internal/logic/refund/refund.go ===\n" +
	"```go\n" +
	"package refund\n\nvar RefundReal = true\n" +
	"```\n"

func TestR14_MarkdownFenceNested(t *testing.T) {
	dir := t.TempDir()
	files, err := ExtractFiles(r14Doc, dir)
	if err != nil {
		t.Fatalf("提取失败: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("期望 3 个文件，got %d: %v", len(files), fileNamesR14(files))
	}
	var readme string
	for _, f := range files {
		if f.Path == "README.md" {
			readme = f.Content
		}
		if f.Path == "internal/controller/order.go" && !strings.Contains(f.Content, "OrderReal") {
			t.Fatalf("真 order.go 内容被幽灵示例覆盖:\n%s", f.Content)
		}
	}
	if readme == "" {
		t.Fatal("README.md 未提取")
	}
	// README 内容必须完整（含 markdown 代码块与示例标记文本）
	for _, want := range []string{"```bash", "go run .", "=== FILE: internal/controller/order.go ===", "以上是示例"} {
		if !strings.Contains(readme, want) {
			t.Fatalf("README 内容不完整，缺 %q:\n%s", want, readme)
		}
	}
	if strings.Contains(readme, "```markdown") {
		t.Fatalf("README 不应含提取器自身围栏:\n%s", readme)
	}
}

func TestR14_StandardFlowUnchanged(t *testing.T) {
	// 标准无嵌套流程回归：闭合与边界与旧逻辑一致
	text := "=== FILE: a.go ===\n```go\npackage a\n```\n=== FILE: b.go ===\n```go\npackage b\n```\n"
	files, err := ExtractFiles(text, t.TempDir())
	if err != nil || len(files) != 2 {
		t.Fatalf("标准流程应不变: %v %v", err, fileNamesR14(files))
	}
	if files[0].Content != "package a\n" || files[1].Content != "package b\n" {
		t.Fatalf("content 边界漂移: %q %q", files[0].Content, files[1].Content)
	}
}

func fileNamesR14(fs []ExtractedFile) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Path)
	}
	return out
}
