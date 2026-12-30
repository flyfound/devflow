package main

// V1.8.1 机制验证 E2E：goframe-vite 档全链（假 LLM 样本 + 真 npm 构建 + 真 MySQL）
// 前置：mysqlsrv 在 127.0.0.1:3306（ping 3999）；无则 Skip。
// 验证的是管道布线（存储约束注入/config.yaml/建库建表自举/npm 构建/契约校验），
// 模型产出质量由用户本地首跑验证——测试内 os.Setenv GOPROXY 走 goproxy.cn。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestV18GoframeViteChain(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过真链")
	}
	if resp, err := http.Get("http://127.0.0.1:3999/ping"); err != nil {
		t.Skip("mysqlsrv 未运行（启动 ~/mysqlsrv/mysqlsrv），跳过真链")
	} else {
		resp.Body.Close()
	}
	if _, err := goBin(); err != nil {
		t.Skip("无 go 命令，跳过")
	}

	t.Setenv("GOPROXY", "https://goproxy.cn,direct")
	t.Setenv("DEEPSEEK_API_KEY", "test-key")

	output, err := os.ReadFile(filepath.Join("testdata", "v18_sample.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	server := newMockV18(t, &calls, string(output))
	defer server.Close()
	t.Setenv("DEEPSEEK_BASE_URL", server.URL)

	dir := filepath.Join(os.TempDir(), "v18chain-dir")
	_ = os.RemoveAll(dir)
	cfg := Config{Model: "fake", MaxTokens: 8192, MaxImplRounds: 3, MaxTestRounds: 3, Framework: "goframe-vite",
		Mysql:   MysqlConf{Host: "127.0.0.1", Port: 3306, User: "devflow", Password: "devflow123", Database: "demo02"},
		DDLSpec: "建表规范.md", Race: true}
	cfgJSON, _ := json.MarshalIndent(cfg, "", "  ")
	if err := osWriteFile(filepath.Join(dir, "devflow.json"), cfgJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	// 冻结基线（跳过 design/approve——机制验证聚焦 build）
	_ = os.MkdirAll(filepath.Join(dir, "01-设计"), 0o755)
	spec := `## 2. 接口契约
2.1 ` + "`" + `GET /cart` + "`" + `：返回购物车总数量。
2.2 ` + "`" + `POST /cart/items` + "`" + `：加购（合并语义）。

## 存储设计
表 cart_item（对齐建表规范.md）：主键自增、唯一键 (anon_id, sku_id) 支撑合并语义。
`
	_ = os.WriteFile(filepath.Join(dir, "01-设计", "规格-v1.md"), []byte(spec), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "建表规范.md"), []byte("1. 必须使用InnoDB存储引擎\n2. 必须使用utf8mb4字符集\n3. 数据表、数据字段必须加入中文注释"), 0o644)
	st := &State{Stage: "approved", SpecVersions: []string{"01-设计/规格-v1.md"}, FrozenBaseline: "01-设计/规格-v1.md"}
	saveState(dir, st)

	if err := cmdBuild(dir); err != nil {
		for name := []string{"构建失败现场.md", "测试失败现场.md", "前端构建失败现场.md"}; len(name) > 0; name = name[1:] {
			if raw, rerr := os.ReadFile(filepath.Join(dir, "03-验证", name[0])); rerr == nil {
				t.Fatalf("build 失败: %v\n--- %s 尾部 ---\n%s", err, name[0], tailStr(string(raw), 1200))
			}
		}
		t.Fatalf("build 失败: %v", err)
	}
	st2, _ := loadState(dir)
	if !st2.Build.Green {
		t.Fatalf("应全绿: %+v", st2.Build)
	}
	if !st2.Build.FrontendOK {
		t.Fatalf("goframe-vite 轮前端契约校验应通过")
	}
	if _, err := os.Stat(filepath.Join(dir, "02-研发", "web", "dist", "index.html")); err != nil {
		t.Fatalf("npm 构建产物应存在: %v", err)
	}
	fmt.Println("V1.8.1 真链全绿：MySQL 建库建表 + gf 分层 + npm 构建 + 契约校验")
}

func tailStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// newMockV18 按 system 提示词分流：实现轮/修复轮/测试轮都返回同一份完整样本
func newMockV18(t *testing.T, calls *[]string, output string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", 400)
			return
		}
		sys := ""
		if len(req.Messages) > 0 {
			sys = req.Messages[0].Content
		}
		*calls = append(*calls, sys)
		resp := map[string]any{
			"id": "1", "object": "chat.completion", "created": 1, "model": "fake",
			"choices": []map[string]any{
				{"index": 0, "message": map[string]any{"role": "assistant", "content": output}, "finish_reason": "stop"},
			},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 10},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
}
