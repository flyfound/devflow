package main

// repair_test.go —— 外科手术式修复（V1.4）测试
// 覆盖：错误解析去重 / PATCH 提取（围栏容忍）/ 行号拼接 / 真实 go build 环境下的端到端修补

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCompileErrors(t *testing.T) {
	out := "main.go:1055:41: expected ',', found '`'\n" +
		"main.go:1056:35: expected ',', found LineAmountCent\n" +
		".\\cart\\handlers.go:365:34: expected '}', found 'EOF'\n" +
		"# demo-01\n"
	hits := parseCompileErrors(out, 2)
	if len(hits) != 2 {
		t.Fatalf("应去重为 2 个文件, got %d: %+v", len(hits), hits)
	}
	if hits[0].file != "main.go" || hits[0].line != 1055 {
		t.Fatalf("第一个 hit 应为 main.go:1055, got %+v", hits[0])
	}
	if hits[1].line != 365 {
		t.Fatalf("第二个 hit 应取同文件首错所在行之后另一文件, got %+v", hits[1])
	}
	if len(parseCompileErrors("无行号错误的输出 undefined: Foo", 2)) != 0 {
		t.Fatalf("无行号错误应返回空")
	}
}

func TestExtractPatch(t *testing.T) {
	if p, ok := extractPatch("=== PATCH ===\n```go\nabc\ndef\n```\n=== END ===\n多余说明"); !ok || p != "abc\ndef" {
		t.Fatalf("围栏+END 应剥离: %q %v", p, ok)
	}
	if p, ok := extractPatch("=== PATCH ===\nabc\n```\n=== END ==="); !ok || p != "abc\n```" {
		t.Fatalf("无配对围栏应保留: %q %v", p, ok)
	}
	if _, ok := extractPatch("没有标记的回复"); ok {
		t.Fatalf("无标记应失败")
	}
	if _, ok := extractPatch("=== PATCH ===\n\n=== END ==="); ok {
		t.Fatalf("空片段应失败")
	}
}

func TestSpliceWindow(t *testing.T) {
	lines := []string{"l1", "l2", "l3", "l4", "l5"}
	got := spliceWindow(lines, 2, 4, "new2\nnew3")
	want := "l1\nnew2\nnew3\nl5"
	if s := strings.Join(got, "\n"); s != want {
		t.Fatalf("拼接错误: got %q want %q", s, want)
	}
}

// 端到端：真实损坏文件 + mock 模型 → 修补 → 真 go build 通过
func TestSurgicalPatchEndToEnd(t *testing.T) {
	dir := t.TempDir()
	osWriteFile(filepath.Join(dir, "go.mod"), []byte("module surgtest\n\ngo 1.21\n"), 0o644)
	broken := "package main\n\nfunc main() {\n\tx := `unclosed\n}\n"
	osWriteFile(filepath.Join(dir, "main.go"), []byte(broken), 0o644)

	res := RunBuildVet(dir)
	if res.Passed {
		t.Fatalf("损坏文件应先构建失败")
	}
	if !strings.Contains(res.Output, "main.go") {
		t.Fatalf("报错应含 main.go 行号信息: %q", res.Output)
	}

	fixed := "package main\n\nfunc main() {\n\tx := \"fixed\"\n\t_ = x\n}\n"
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Messages) < 2 || !strings.Contains(body.Messages[1].Content, "完整报错输出") {
			t.Errorf("修补请求应含完整报错输出")
		}
		writeJSON(t, w, map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": "=== PATCH ===\n```go\n" + fixed + "```\n=== END ==="}, "finish_reason": "stop"},
			},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 10},
		})
	}))
	defer srv.Close()

	passed, _ := SurgicalPatch(dir, newTestClient(t, srv), res.Output)
	if !passed {
		t.Fatalf("端到端修补应通过")
	}
	if calls != 1 {
		t.Fatalf("应恰好 1 次修补调用, got %d", calls)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "main.go"))
	if !strings.Contains(string(b), `"fixed"`) {
		t.Fatalf("文件应已回写修补内容: %q", string(b))
	}
	// 复核：再次构建应通过
	if res2 := RunBuildVet(dir); !res2.Passed {
		t.Fatalf("修补后真实构建应通过: %s", res2.Output)
	}
}
