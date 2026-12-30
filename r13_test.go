package main

// R13 回归：确定性缺包清单 + README/历史数据门槛

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestR13_ExtractMissingPackages(t *testing.T) {
	// 现场 2026-12-27 原样（is not in std 包路径为规范 slash）
	out := "internal/cmd/cmd.go:18:2: package b2c-admin/internal/logic/oplog is not in std (D:\\Program Files\\Go\\src\\b2c-admin\\internal\\logic\\oplog)\n" +
		"internal/middleware/authmw/auth.go:9:2: package b2c-admin/internal/dao is not in std\n" +
		"internal/middleware/authmw/auth.go:11:2: package b2c-admin/internal/response is not in std\n" +
		"some.go:1:1: package github.com/foo/bar is not in std"
	got := extractMissingPackages(out, "b2c-admin")
	want := []string{"internal/logic/oplog", "internal/dao", "internal/response"}
	if len(got) != 3 {
		t.Fatalf("期望 3 个项目内包（外域包过滤），got %v", got)
	}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("got[%d]=%s, want %s", i, got[i], w)
		}
	}
	if len(extractMissingPackages(out, "")) != 0 {
		t.Fatal("module 为空时应返回空（防误提取）")
	}
}

func TestR13_CompletenessREADMEAndSeed(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main(){}"), 0o644)
	os.WriteFile(filepath.Join(dir, "x_test.go"), []byte("package main"), 0o644)
	for _, layer := range []string{"internal/dao", "internal/logic", "internal"} {
		os.MkdirAll(filepath.Join(dir, layer), 0o755)
	}
	cfg := Config{Framework: "goframe-vite", DDLSpec: "规范.md"}
	os.WriteFile(filepath.Join(dir, "schema.sql"), []byte("CREATE TABLE t(id INT);"), 0o644)

	_, gaps := checkProjectCompleteness(dir, cfg)
	joined := strings.Join(gaps, "；")
	if !strings.Contains(joined, "INSERT INTO") {
		t.Fatalf("缺 INSERT INTO 应打回: %v", gaps)
	}
	if !strings.Contains(joined, "README.md") {
		t.Fatalf("缺 README 应打回: %v", gaps)
	}

	os.WriteFile(filepath.Join(dir, "schema.sql"), []byte("CREATE TABLE t(id INT); INSERT INTO t VALUES(1);"), 0o644)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# 启动\n\ncd web && npm install && npm run dev\n"), 0o644)
	ok, gaps2 := checkProjectCompleteness(dir, cfg)
	if !ok {
		t.Fatalf("补齐后应通过: %v", gaps2)
	}
}
