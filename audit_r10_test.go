package main

// R10 体检补测：DELETE 边角加固（main.go 禁删/大小写/destDirs 大小写不敏感）

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAudit_DeleteMainForbidden(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main"), 0o644)
	os.WriteFile(filepath.Join(dir, "MAIN.GO"), []byte("package main"), 0o644)
	// main.go 与大小写变体全部拒绝
	if got := ExtractDeletes("=== DELETE: main.go ===\n=== DELETE: MAIN.GO ===\n", dir); len(got) != 0 {
		t.Fatalf("main.go 应禁删（含大小写变体），got %v", got)
	}
	// 托管文件大小写变体也拒绝
	if got := ExtractDeletes("=== DELETE: GO.MOD ===\n=== DELETE: State.JSON ===\n", dir); len(got) != 0 {
		t.Fatalf("托管文件大小写变体应拒绝，got %v", got)
	}
}

func TestAudit_GuardedCaseInsensitive(t *testing.T) {
	dir := t.TempDir()
	mw := filepath.Join(dir, "internal", "middleware")
	os.MkdirAll(mw, 0o755)
	os.WriteFile(filepath.Join(mw, "old.go"), []byte("package m"), 0o644)
	// 落点目录大小写不同（Internal/Middleware vs internal/middleware）——Windows 同目录，应放行
	files := []ExtractedFile{{Path: "Internal/Middleware/new.go", Content: "package m"}}
	n := ApplyDeletesGuarded(dir, []string{"internal/middleware/old.go"}, files)
	if n != 1 {
		t.Fatalf("大小写不敏感匹配应放行，got %d", n)
	}
}

func TestAudit_UndefinedReBackslash(t *testing.T) {
	// Windows go build 输出的 backslash 路径必须能匹配
	out := `internal\logic\auth.go:57:24: undefined: time`
	ms := undefinedRe.FindAllStringSubmatch(out, -1)
	if len(ms) != 1 || ms[0][1] != `internal\logic\auth.go` || ms[0][2] != "time" {
		t.Fatalf("backslash 路径应匹配: %v", ms)
	}
}
