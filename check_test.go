package main

// check_test.go —— 存量项目 check 命令

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCmdCheck通过(t *testing.T) {
	if _, err := goBin(); err != nil {
		t.Skip("无 go 命令，跳过")
	}
	dir := writeModule(t)
	os.WriteFile(filepath.Join(dir, "main_test.go"), []byte("package main\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"), 0o644)
	if err := cmdCheck(dir, 0); err != nil {
		t.Fatalf("存量模块 check 应通过: %v", err)
	}
}

func TestCmdCheck失败检出(t *testing.T) {
	if _, err := goBin(); err != nil {
		t.Skip("无 go 命令，跳过")
	}
	dir := writeModule(t)
	os.WriteFile(filepath.Join(dir, "main_test.go"), []byte("package main\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 4 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"), 0o644)
	if err := cmdCheck(dir, 0); err == nil {
		t.Fatal("断言错误的测试应导致 check 失败")
	}
}

func TestCmdCheck非Go模块报错(t *testing.T) {
	dir := t.TempDir()
	err := cmdCheck(dir, 0)
	if err == nil || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("非 Go 模块应明确报错: %v", err)
	}
}
