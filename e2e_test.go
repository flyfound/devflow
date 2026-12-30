package main

// e2e_test.go —— 用 mock DeepSeek 服务器端到端跑完整流水线
// 验证的是编排机制（状态机、文件流转、确定性验证层），提示词质量由真机盲测背书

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

const cannedSpec = `# 验收操典模板（设计 → 研发/测试 交接契约）

## 1. 范围

### 1.1 做什么
1. 提供整数加法函数 Add

### 1.2 明确不做（Non-goals）
1. 浮点数、溢出处理

## 2. 接口契约
函数级契约：Add(a, b int) int，返回 a+b。

## 2.1 错误码优先级
不适用（纯函数）。

## 2.2 HTTP 状态码与业务码映射
不适用（纯函数）。

## 3. 可证伪验收标准

**A1**：Given 任意两个整数 When 调用 Add Then 返回其算术和。
证伪方式：表驱动测试，覆盖正负零。

## 4. 边界与异常
- 不处理溢出（Non-goals 已排除）

## 5. 不确定项决策记录

| 需求原文没说清的点 | 本设计的决策 | 理由 |
|---|---|---|
| 数值范围 | int 溢出不处理 | 需求未提及大数场景 |
`

const cannedImpl = `=== FILE: go.mod ===
` + "```" + `
module demo

go 1.24
` + "```" + `

=== FILE: main.go ===
` + "```go" + `
package main

// Add 整数加法（规格 A1）
func Add(a, b int) int {
        return a + b
}

func main() {
        _ = Add(1, 2)
}
` + "```"

const cannedTests = `=== FILE: main_test.go ===
` + "```go" + `
package main

import "testing"

// A1: 表驱动验证加法
func TestAdd(t *testing.T) {
        cases := []struct {
                a, b, want int
        }{
                {1, 2, 3},
                {-1, 1, 0},
                {0, 0, 0},
        }
        for _, c := range cases {
                if got := Add(c.a, c.b); got != c.want {
                        t.Errorf("Add(%d,%d) = %d, want %d", c.a, c.b, got, c.want)
                }
        }
}
` + "```"

const cannedAudit = `# 独立 QA 审查报告

## 1. 逐条核验表
| 条款 | 判定 |
|---|---|
| A1 | 有效 |

## 4. 总体判定
验收通过率：1/1 = 100%
建议放行：是
`

func newMockDeepSeek(t *testing.T, calls *[]string) *httptest.Server {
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

		var content string
		switch {
		case strings.Contains(sys, "资深后端系统设计工程师"):
			content = cannedSpec
		case strings.Contains(sys, "修复实现使其通过"):
			content = cannedImpl // 修复轮也回正常实现（防意外触发）
		case strings.Contains(sys, "只实现规格") || strings.Contains(sys, "只输出实现文件"):
			content = cannedImpl
		case strings.Contains(sys, "编写测试") || strings.Contains(sys, "一次性修复全部报错"):
			content = cannedTests
		case strings.Contains(sys, "独立 QA 审查员"):
			content = cannedAudit
		default:
			content = cannedSpec
		}
		resp := map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 50},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
}

func TestDevflowE2E(t *testing.T) {
	if _, err := goBin(); err != nil {
		t.Skip("无 go 命令，跳过")
	}
	var calls []string
	server := newMockDeepSeek(t, &calls)
	defer server.Close()

	t.Setenv("DEEPSEEK_API_KEY", "test-key")
	t.Setenv("DEEPSEEK_BASE_URL", server.URL)

	dir := t.TempDir()

	// 1. init
	if err := cmdInit(dir); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "00-输入", "验收操典模板.md")); err != nil {
		t.Fatal("init 应生成验收操典模板")
	}

	// 2. design（v1）
	if err := cmdDesign(dir); err != nil {
		t.Fatalf("design: %v", err)
	}
	state, _ := loadState(dir)
	if len(state.SpecVersions) != 1 {
		t.Fatalf("应有 1 版规格，实际 %d", len(state.SpecVersions))
	}

	// 3. approve（直接带批注，跳过交互）
	if err := cmdApprove(dir, "测试批注：规格可证伪，批准"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	state, _ = loadState(dir)
	if state.FrozenBaseline == "" {
		t.Fatal("批准后应有冻结基线")
	}
	if !strings.Contains(mustRead(filepath.Join(dir, state.FrozenBaseline)), "测试批注") {
		t.Fatal("冻结基线应包含批注")
	}

	// 4. build（研发循环：实现→测试，确定性验证真跑 go build/vet/test）
	if err := cmdBuild(dir); err != nil {
		t.Fatalf("build: %v", err)
	}
	state, _ = loadState(dir)
	if !state.Build.Green {
		t.Fatalf("build 应全绿: %+v", state.Build)
	}
	for _, f := range []string{"go.mod", "main.go", "main_test.go"} {
		if _, err := os.Stat(filepath.Join(dir, devDir, f)); err != nil {
			t.Fatalf("研发产物缺失: %s", f)
		}
	}

	// 5. audit
	if err := cmdAudit(dir); err != nil {
		t.Fatalf("audit: %v", err)
	}
	state, _ = loadState(dir)
	if !strings.Contains(state.AuditVerdict, "是") {
		t.Fatalf("审查判定应为放行: %q", state.AuditVerdict)
	}
	if !strings.Contains(mustRead(filepath.Join(dir, "03-验证", "审查报告.md")), "建议放行：是") {
		t.Fatal("审查报告内容缺失")
	}

	// 6. report
	if err := cmdReport(dir); err != nil {
		t.Fatalf("report: %v", err)
	}
	report := mustRead(filepath.Join(dir, "报告.md"))
	if !strings.Contains(report, "Token 账") || !strings.Contains(report, "5") {
		t.Fatalf("报告应包含 token 账与调用统计: %s", report)
	}

	// 调用记账完整性（V1.7.6 新语义）：design 的 1 次在 build 开工时归档进 HistoryCalls，
	// 本轮账 = impl1 + tests1 + audit1 = 3，归档 1 次，总账仍为 4——账不混轮次
	if len(state.Calls) < 3 || state.HistoryCalls < 1 {
		t.Fatalf("本轮应≥3次调用且至少归档1次，实际 本轮%d/归档%d", len(state.Calls), state.HistoryCalls)
	}
	if len(state.Calls)+state.HistoryCalls < 4 {
		t.Fatalf("总账应≥4次（本轮+归档），实际 %d", len(state.Calls)+state.HistoryCalls)
	}
	in, out := totalTokens(state)
	if in == 0 || out == 0 {
		t.Fatalf("token 账为零: in=%d out=%d", in, out)
	}
	fmt.Printf("E2E 完成：%d 次调用，in=%d out=%d\n", len(state.Calls), in, out)
}

func TestTruncateWarning(t *testing.T) {
	r := ChatResult{FinishReason: "length"}
	w := truncateWarning(r, "测试", 4095)
	if w == "" || !strings.Contains(w, "4095") {
		t.Fatalf("截断警告不符: %q", w)
	}
	if truncateWarning(ChatResult{FinishReason: "stop"}, "测试", 4095) != "" {
		t.Fatal("正常结束不应有警告")
	}
}
