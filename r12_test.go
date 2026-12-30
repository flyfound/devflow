package main

// R12 回归：test 阶段 stdlib import 自愈（go build 不编译测试文件的自愈盲区）

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestR12_TestFileImportSelfHeal(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644)
	tf := filepath.Join(dir, "cmd_test.go")
	os.WriteFile(tf, []byte("package cmd\n\nimport (\n\t\"testing\"\n)\n\nfunc TestX(t *testing.T) {\n\tvar w sync.WaitGroup\n\tw.Add(1)\n\tw.Done()\n\t_ = httptest.NewServer(nil)\n\tvar c int32\n\tatomic.AddInt32(&c, 1)\n}"), 0o644)
	// 模拟 go test 输出（Windows backslash 路径形态）
	out := "cmd_test.go:6:12: undefined: sync\ncmd_test.go:9:7: undefined: httptest\ncmd_test.go:11:3: undefined: atomic"
	fixed, _ := AutoFixMechanical(dir, out)
	if !fixed {
		t.Fatal("test 输出的漏 import 应自愈成功")
	}
	raw := mustRead(tf)
	for _, want := range []string{`"sync"`, `"net/http/httptest"`, `"sync/atomic"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("测试文件缺 import %s:\n%s", want, raw)
		}
	}
	// gofmt 兜底后应是合法 Go 文件
}

func TestR12_HttptestInMap(t *testing.T) {
	if stdlibPkgOf["httptest"] != "net/http/httptest" {
		t.Fatal("httptest 映射缺失（b2c-admin 现场三漏之一）")
	}
	if stdlibPkgOf["atomic"] != "sync/atomic" || stdlibPkgOf["sync"] != "sync" {
		t.Fatal("sync/atomic 映射缺失")
	}
}
