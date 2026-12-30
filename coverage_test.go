package main

// coverage_test.go —— A 标准覆盖度门槛（V1.6）测试

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpecANumbers(t *testing.T) {
	spec := "# 规格\n\n## 3. 可证伪验收标准\n\n**A1**：Given x When y Then z。\n**A2**：xxx\n正文里提到的 A5 不算（无粗体）。\n**A10**：边界编号\n**A2**：重复应去重\n"
	got := specANumbers(spec)
	want := "A1,A2,A10"
	if strings.Join(got, ",") != want {
		t.Fatalf("应提取并数值排序去重: got %v want %s", got, want)
	}
	if len(specANumbers("无 A 标准的文本")) != 0 {
		t.Fatalf("无标准应返回空")
	}
}

func TestTestACoverage(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "cart")
	os.MkdirAll(sub, 0o755)
	osWriteFile(filepath.Join(dir, "a_test.go"), []byte("package main\n\n// A1\nfunc TestA1(t) {}\n"), 0o644)
	osWriteFile(filepath.Join(sub, "b_test.go"), []byte("package cart\n\n// A3 归因: 测试错\nfunc TestA3(t) {}\n"), 0o644)
	osWriteFile(filepath.Join(dir, "impl.go"), []byte("package main\n\n// A2 这个注释在实现文件里不应计数\nfunc f() {}\n"), 0o644)

	missing := testACoverage(dir, []string{"A1", "A2", "A3", "A10"})
	if len(missing) != 2 || missing[0] != "A2" || missing[1] != "A10" {
		t.Fatalf("应缺 A2（实现文件不算）和 A10: %v", missing)
	}
	if got := testACoverage(dir, []string{"A1", "A3"}); len(got) != 0 {
		t.Fatalf("已覆盖应返回空: %v", got)
	}
}
