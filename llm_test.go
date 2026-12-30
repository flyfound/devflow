package main

// llm_test.go —— 通用换模型的 env 兼容性

import "testing"

func TestNewLLMClientEnvFallback(t *testing.T) {
	// 只有通用变量 LLM_API_KEY 也能构造
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("LLM_API_KEY", "generic-key")
	c, err := NewLLMClient("glm-4-plus", 4096)
	if err != nil || c.APIKey != "generic-key" {
		t.Fatalf("LLM_API_KEY 应生效: %v %+v", err, c)
	}

	// 两个都设置时 DEEPSEEK_API_KEY 优先（向后兼容）
	t.Setenv("DEEPSEEK_API_KEY", "ds-key")
	c, err = NewLLMClient("", 0)
	if err != nil || c.APIKey != "ds-key" {
		t.Fatalf("DEEPSEEK_API_KEY 应优先: %v %+v", err, c)
	}
	if c.Model != "DeepSeek-V4.1-Flash" || c.MaxTokens != 8192 {
		t.Fatalf("默认值不符: model=%s tokens=%d", c.Model, c.MaxTokens)
	}

	// 都为空时报错
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("LLM_API_KEY", "")
	if _, err := NewLLMClient("", 0); err == nil {
		t.Fatal("无 key 应报错")
	}
}
