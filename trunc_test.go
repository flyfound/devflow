package main

// trunc_test.go —— 截断续写机制测试（2026-12-22 购物车构建 3 轮全部被 8192 tokens 截断后引入）
// 覆盖：单段正常 / 两段拼接 / 五段封顶后仍截断要如实上报 length / 续写请求必须回带 assistant 部分输出

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func chatResp(content, finish string, pt, ct int) map[string]any {
	return map[string]any{
		"choices": []map[string]any{
			{"message": map[string]any{"role": "assistant", "content": content}, "finish_reason": finish},
		},
		"usage": map[string]any{"prompt_tokens": pt, "completion_tokens": ct},
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, v map[string]any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func newTestClient(t *testing.T, srv *httptest.Server) *LLMClient {
	t.Helper()
	return &LLMClient{APIKey: "k", Model: "m", MaxTokens: 8192, BaseURL: srv.URL, HTTP: srv.Client(), Timeout: 10 * time.Second}
}

// 单段 finish=stop：行为与旧版完全一致
func TestChatNoTruncation(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		writeJSON(t, w, chatResp("HELLO", "stop", 10, 5))
	}))
	defer srv.Close()
	res, err := newTestClient(t, srv).Chat("sys", "user")
	if err != nil || res.Content != "HELLO" || res.FinishReason != "stop" {
		t.Fatalf("单段应原样返回: %v %+v", err, res)
	}
	if calls != 1 || res.PromptTokens != 10 || res.CompletionTokens != 5 {
		t.Fatalf("不应有续写调用: calls=%d %+v", calls, res)
	}
}

// 两段：第一段 length，续写后拼接；续写请求必须回带 assistant 部分输出
func TestChatContinuationTwoParts(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			writeJSON(t, w, chatResp("PART1", "length", 10, 100))
			return
		}
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("解析请求失败: %v", err)
		}
		if len(body.Messages) != 4 {
			t.Errorf("续写请求应有 4 条消息(system/user/assistant/user), got %d", len(body.Messages))
		}
		if len(body.Messages) == 4 {
			if body.Messages[2].Role != "assistant" || body.Messages[2].Content != "PART1" {
				t.Errorf("第 3 条应为 assistant 且内容=已输出部分, got %s:%q", body.Messages[2].Role, body.Messages[2].Content)
			}
			if body.Messages[3].Role != "user" {
				t.Errorf("第 4 条应为续写指令 user, got %s", body.Messages[3].Role)
			}
		}
		writeJSON(t, w, chatResp("PART2", "stop", 50, 80))
	}))
	defer srv.Close()
	res, err := newTestClient(t, srv).Chat("sys", "user")
	if err != nil || res.Content != "PART1PART2" {
		t.Fatalf("应拼接为 PART1PART2: %v %q", err, res.Content)
	}
	if calls != 2 {
		t.Fatalf("应恰好 2 次调用, got %d", calls)
	}
	// token 账合并：prompt 10+50=60, completion 100+80=180
	if res.PromptTokens != 60 || res.CompletionTokens != 180 {
		t.Fatalf("token 账应合并: %+v", res)
	}
	if res.FinishReason != "stop" {
		t.Fatalf("finish_reason 应取最后一次, got %s", res.FinishReason)
	}
}

// 五段封顶：4 次续写后仍 length，如实返回 length（截断警告会正常触发）
func TestChatContinuationCap(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		writeJSON(t, w, chatResp("X", "length", 1, 1))
	}))
	defer srv.Close()
	res, err := newTestClient(t, srv).Chat("sys", "user")
	if err != nil {
		t.Fatalf("封顶不应报错: %v", err)
	}
	if calls != 9 || len(res.Content) != 9 || res.FinishReason != "length" {
		t.Fatalf("应 1+8 段封顶且如实上报 length: calls=%d len=%d finish=%s", calls, len(res.Content), res.FinishReason)
	}
}

// V1.7.5 回归（2026-12-23 audit 实测）：推理型模型（GLM-5.3-Flash）在超大输入下
// 次次把 8192 输出预算烧在思考上、正文零字——旧逻辑会傻续写 4 次（合计 40060 tok）并写出空报告。
// 新逻辑：零正文+截断 = 立即报错，不续写、不写空文件。
func TestChatEmptyTruncationAborts(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		writeJSON(t, w, chatResp("", "length", 181465, 8000))
	}))
	defer srv.Close()
	_, err := newTestClient(t, srv).Chat("sys", "user")
	if err == nil {
		t.Fatalf("零正文+截断必须报错，不能返回空内容")
	}
	if !strings.Contains(err.Error(), "零正文") || !strings.Contains(err.Error(), "换非推理档") {
		t.Fatalf("报错须含根因与处置指引: %v", err)
	}
	if calls != 1 {
		t.Fatalf("零正文时续写无意义，应恰好 1 次调用即中止, got %d", calls)
	}
}
