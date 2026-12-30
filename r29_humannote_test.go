package main

// r29_humannote_test.go —— 人工指令箱消费语义回归

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDrainHumanNotes(t *testing.T) {
	dir := t.TempDir()
	// 空箱 → ""
	if got := drainHumanNotes(dir); got != "" {
		t.Fatalf("空箱应返回空，得到 %q", got)
	}
	// 写入 → 读出 + 文件被删（消费型）
	want := "所有列表接口必须支持分页参数"
	p := filepath.Join(dir, "人工指令.md")
	if err := os.WriteFile(p, []byte("## 工作台指令\n\n"+want+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := drainHumanNotes(dir)
	if !strings.Contains(got, want) {
		t.Fatalf("读出内容不含指令: %q", got)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("消费后指令文件应被删除（防重复注入）")
	}
	// 二次读 → 空
	if got := drainHumanNotes(dir); got != "" {
		t.Fatalf("消费后应返回空，得到 %q", got)
	}
}

func TestAppendHumanNotes(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "人工指令.md"), []byte("禁止使用 panic 做流程控制"), 0o644)
	user := appendHumanNotes(dir, "spec 主体")
	if !strings.Contains(user, "【人工最新指令") || !strings.Contains(user, "禁止使用 panic") {
		t.Fatalf("user 未含人工指令段: %q", user)
	}
	// 消费后不再追加
	user2 := appendHumanNotes(dir, "spec 主体")
	if strings.Contains(user2, "人工最新指令") {
		t.Fatal("消费后不应重复注入")
	}
}
