package main

import (
	"os"
	"path/filepath"
	"testing"
)

// V1.9.1 回归：重置归档旧产物、保留输入与配置，重置后可重新 design
func TestCmdReset(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "00-输入"), 0o755)
	_ = osWriteFile(filepath.Join(dir, "00-输入", "需求原始描述.md"), []byte("原话"), 0o644)
	_ = osWriteFile(filepath.Join(dir, "devflow.json"), []byte("{}"), 0o644)
	_ = osWriteFile(filepath.Join(dir, "建表规范.txt"), []byte("规范"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "01-设计"), 0o755)
	_ = osWriteFile(filepath.Join(dir, "01-设计", "规格-v1.md"), []byte("旧规格"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "02-研发"), 0o755)
	_ = osWriteFile(filepath.Join(dir, "02-研发", "main.go"), []byte("旧残缺"), 0o644)
	_ = osWriteFile(filepath.Join(dir, "state.json"), []byte(`{"stage":"verified"}`), 0o644)
	_ = osWriteFile(filepath.Join(dir, "报告.md"), []byte("旧报告"), 0o644)

	if err := cmdReset(dir); err != nil {
		t.Fatalf("reset: %v", err)
	}

	// 归档区含旧产物（递归检查）
	expect := map[string]bool{"state.json": false, "报告.md": false, "规格-v1.md": false, "main.go": false}
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if _, ok := expect[filepath.Base(path)]; ok {
				expect[filepath.Base(path)] = true
			}
		}
		return nil
	})
	for name, ok := range expect {
		if !ok {
			t.Fatalf("归档区应含 %s", name)
		}
	}

	// 原位保留输入/配置，无旧状态残留
	if _, err := os.Stat(filepath.Join(dir, "00-输入", "需求原始描述.md")); err != nil {
		t.Fatal("需求原话应保留")
	}
	if _, err := os.Stat(filepath.Join(dir, "devflow.json")); err != nil {
		t.Fatal("devflow.json 应保留")
	}
	if _, err := os.Stat(filepath.Join(dir, "建表规范.txt")); err != nil {
		t.Fatal("建表规范应保留")
	}
	// V1.9.2R3 新语义：旧 state 归档 + 新初始 state 重建（design 入口需要 state.json，
	// 不重建用户必撞"先执行 init"而 init 会覆盖输入）
	for _, gone := range []string{"01-设计", "02-研发", "报告.md"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); err == nil {
			t.Fatalf("%s 应已归档移出原位", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal("reset 后应重建初始 state.json（design 入口需要）")
	}
	// 归档目录里应有旧 state（可追溯）
	archives, _ := filepath.Glob(filepath.Join(dir, "archive", "重置-*", "state.json"))
	if len(archives) == 0 {
		t.Fatal("旧 state.json 应在归档目录中可追溯")
	}

	// 二次重置：应正常执行（重建的初始 state 也允许被归档重置）
	if err := cmdReset(dir); err != nil {
		t.Fatalf("二次重置应成功: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal("二次重置后 state.json 仍应存在")
	}
	// 再造一个只有 01-设计 的场景测试防呆分支
	dir2 := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir2, "01-设计"), 0o755)
	if err := cmdReset(dir2); err != nil {
		t.Fatalf("仅设计目录也应可归档: %v", err)
	}
	// V1.9.2R3b 新语义：完全干净目录 → 补建初始 state（返回 nil），
	// 不再报错——用户实锤：此前 reset 归档 state 后再 reset 撞防呆分支，重建永不执行
	dir3 := t.TempDir()
	if err := cmdReset(dir3); err != nil {
		t.Fatalf("干净目录 reset 应补建 state 而非报错: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir3, "state.json")); err != nil {
		t.Fatal("干净目录 reset 后 state.json 应已补建")
	}
}
