package main

// mutate_test.go —— 变异测试：击杀/还原机制

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunMutations击杀(t *testing.T) {
	if _, err := goBin(); err != nil {
		t.Skip("无 go 命令，跳过")
	}
	dir := t.TempDir()
	// 源码含一个 == 比较位；测试同时覆盖 true/false 两分支 → 任何翻转都会被击杀
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc IsOne(x int) bool {\n\treturn x == 1\n}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "main_test.go"), []byte("package main\n\nimport \"testing\"\n\nfunc TestIsOne(t *testing.T) {\n\tif !IsOne(1) {\n\t\tt.Fatal(\"1 应为 true\")\n\t}\n\tif IsOne(2) {\n\t\tt.Fatal(\"2 应为 false\")\n\t}\n}\n"), 0o644)

	total, killed, detail := RunMutations(dir, 5, false)
	if total != 1 || killed != 1 {
		t.Fatalf("应收集 1 个变异且全部击杀，实际 total=%d killed=%d", total, killed)
	}
	if !strings.Contains(detail, "击杀") {
		t.Fatalf("记录应含击杀: %s", detail)
	}
	// 关键：文件必须已还原
	if strings.Contains(mustRead(filepath.Join(dir, "main.go")), "!=") {
		t.Fatal("变异后文件必须还原")
	}
}

func TestCollectMutations跳过注释与tag(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.go"), []byte(`package main

// 注释里的 == 不算
type A struct {
	Name string `+"`json:\"name\"`"+`
}

func F(a, b string) bool {
	return a == b
}
`), 0o644)
	muts := collectMutations(dir)
	if len(muts) != 1 {
		t.Fatalf("应只收集函数体内的 1 个比较位，实际 %d: %+v", len(muts), muts)
	}
}
