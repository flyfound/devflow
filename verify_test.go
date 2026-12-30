package main

// verify_test.go —— 确定性验证层：import 自愈、build/vet、测试降级

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeModule(t *testing.T) string {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":  "module demo\n\ngo 1.24\n",
		"main.go": "package main\n\nimport (\n\t\"fmt\"\n)\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n\nfunc main() {\n\tfmt.Println(Add(1, 2))\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestFixRemoveImport(t *testing.T) {
	if _, err := goBin(); err != nil {
		t.Skip("无 go 命令，跳过")
	}
	dir := writeModule(t)
	mainGo := filepath.Join(dir, "main.go")

	// 注入一个未使用的 import
	src := strings.Replace(mustRead(mainGo), "import (", "import (\n\t\"strings\"", 1)
	os.WriteFile(mainGo, []byte(src), 0o644)

	if !fixRemoveImport(mainGo, "strings") {
		t.Fatal("应成功移除未使用 import")
	}
	res := RunBuildVet(dir)
	if !res.Passed {
		t.Fatalf("移除后应通过 build+vet: %s", res.Output)
	}
}

func TestRunBuildVet失败检出(t *testing.T) {
	if _, err := goBin(); err != nil {
		t.Skip("无 go 命令，跳过")
	}
	dir := writeModule(t)
	// 注入编译错误：未定义符号
	broken := strings.Replace(mustRead(filepath.Join(dir, "main.go")), "return a + b", "return a + b + undefinedVar", 1)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte(broken), 0o644)

	res := RunBuildVet(dir)
	if res.Passed {
		t.Fatal("编译错误应被检出")
	}
	if !strings.Contains(res.Output, "undefinedVar") {
		t.Fatalf("输出应包含错误信息: %s", res.Output)
	}
}

func TestRunTests通过(t *testing.T) {
	if _, err := goBin(); err != nil {
		t.Skip("无 go 命令，跳过")
	}
	dir := writeModule(t)
	os.WriteFile(filepath.Join(dir, "main_test.go"), []byte("package main\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"), 0o644)
	res := RunTests(dir, true)
	if !res.Passed {
		t.Fatalf("测试应通过: %s", res.Output)
	}
	if res.Coverage == "" {
		t.Fatal("应报告覆盖率")
	}
}
