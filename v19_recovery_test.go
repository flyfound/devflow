package main

// V1.9.1 回归：b2c-admin 实测失败场景——模型自伤（field/method 同名 + go1.23 语法 + go.mod 1.21）
// 修复轮定向收敛 + go.mod lang 强制提升 + 完整性门槛

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV19DuplicateNameRecovery(t *testing.T) {
	if testing.Short() {
		t.Skip("short 跳过")
	}
	if resp, err := http.Get("http://127.0.0.1:3999/ping"); err != nil {
		t.Skip("mysqlsrv 未运行")
	} else {
		resp.Body.Close()
	}
	if _, err := goBin(); err != nil {
		t.Skip("无 go 命令")
	}

	t.Setenv("GOPROXY", "https://goproxy.cn,direct")
	t.Setenv("DEEPSEEK_API_KEY", "test-key")

	broken, err := os.ReadFile(filepath.Join("testdata", "v18_broken.txt"))
	if err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(filepath.Join("testdata", "v18_sample.txt"))
	if err != nil {
		t.Fatal(err)
	}

	// mock：首轮/测试轮返回坏版，修复轮（system 含"修复"）返回好版
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := ""
		if len(req.Messages) > 0 {
			sys = req.Messages[0].Content
		}
		content := string(broken)
		if strings.Contains(sys, "修复实现使其通过 go build") || strings.Contains(sys, "编写测试") || strings.Contains(sys, "一次性修复全部报错") {
			// 修复轮/测试轮返回好版（真实模型会修好实现并补测试——此处模拟收敛路径）
			content = string(good)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "1", "object": "chat.completion", "created": 1, "model": "fake",
			"choices": []map[string]any{
				{"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"},
			},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 10},
		})
	}))
	defer srv.Close()
	t.Setenv("DEEPSEEK_BASE_URL", srv.URL)

	dir := filepath.Join(os.TempDir(), "v19recovery")
	_ = os.RemoveAll(dir)
	cfg := Config{Model: "fake", MaxTokens: 8192, MaxImplRounds: 3, MaxTestRounds: 3, Framework: "goframe-vite",
		Mysql:   MysqlConf{Host: "127.0.0.1", Port: 3306, User: "devflow", Password: "devflow123", Database: "demo02"},
		DDLSpec: "建表规范.txt", Race: true}
	cfgJSON, _ := json.MarshalIndent(cfg, "", "  ")
	if err := osWriteFile(filepath.Join(dir, "devflow.json"), cfgJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(dir, "01-设计"), 0o755)
	spec := "## 2. 接口契约\n2.1 `GET /cart`：返回购物车总数量。\n2.2 `POST /cart/items`：加购（合并语义）。\n\n## 存储设计\n表 cart_item（对齐建表规范.txt）：主键自增、唯一键 (anon_id, sku_id)。\n"
	_ = osWriteFile(filepath.Join(dir, "01-设计", "规格-v1.md"), []byte(spec), 0o644)
	_ = osWriteFile(filepath.Join(dir, "建表规范.txt"), []byte("1. 必须使用InnoDB存储引擎"), 0o644)
	st := &State{Stage: "approved", SpecVersions: []string{"01-设计/规格-v1.md"}, FrozenBaseline: "01-设计/规格-v1.md"}
	saveState(dir, st)

	if err := cmdBuild(dir); err != nil {
		t.Fatalf("修复轮应收敛: %v", err)
	}
	st2, _ := loadState(dir)
	if !st2.Build.Green || !st2.Build.FrontendOK {
		t.Fatalf("应全绿: %+v", st2.Build)
	}
	// go.mod lang ≥1.22 即合格（依赖模块可能要求更高版本，tidy 会传播提升——合法且更宽松）
	mod := mustRead(filepath.Join(dir, "02-研发", "go.mod"))
	if !goModLangAtLeast(mod, 1, 22) {
		t.Fatalf("go.mod lang 应 ≥1.22（b2c-admin 教训）: %s", firstLines(mod, 8))
	}
	fmt.Println("V1.9.1 回归全绿：重名错误+语法降级修复收敛，go.mod lang 已托管")
}

// goModLangAtLeast 检查 go.mod 的 lang 版本下限（tidy 可能传播提升到更高版本——合法）
func goModLangAtLeast(mod string, major, minor int) bool {
	for _, line := range strings.Split(mod, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "go ") {
			parts := strings.Split(strings.TrimPrefix(line, "go "), ".")
			if len(parts) >= 2 {
				var m, n int
				_, _ = fmt.Sscanf(parts[0], "%d", &m)
				_, _ = fmt.Sscanf(parts[1], "%d", &n)
				return m > major || (m == major && n >= minor)
			}
		}
	}
	return false
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}
