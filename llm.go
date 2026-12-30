package main

// llm.go —— DeepSeek API 客户端（OpenAI 兼容协议，零第三方依赖）
// 安全约定：API key 只从环境变量 DEEPSEEK_API_KEY 读取，绝不写入任何文件

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type LLMClient struct {
	Fast      bool   // r33：大脑用——网络失败立即返回错误（不 4 轮重试 17s），交降级链
	BaseURL   string // 默认 https://api.deepseek.com，可用环境变量 DEEPSEEK_BASE_URL 覆盖（测试/mock 用）
	APIKey    string
	Model     string
	MaxTokens int
	Timeout   time.Duration // 单次调用超时（R17：大 max_tokens 下生成 16k+ tokens 需 300s+，默认 600）
	HTTP      *http.Client
}

type ChatResult struct {
	Content          string
	PromptTokens     int
	CompletionTokens int
	Seconds          float64
	FinishReason     string
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model     string        `json:"model"`
	Messages  []chatMessage `json:"messages"`
	MaxTokens int           `json:"max_tokens"`
	Stream    bool          `json:"stream"`
}

type chatResponse struct {
	Choices []struct {
		Message      chatMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// NewLLMClient 从环境变量构造客户端；key 缺失时返回错误
// 通用换模型：DEEPSEEK_API_KEY / LLM_API_KEY 任一 + DEEPSEEK_BASE_URL 指向任意 OpenAI 兼容端点
// NewLLMClientWith —— r33：serve 调度大脑用（显式 base/key/model，不读环境变量）
func NewLLMClientWith(model, base, key string, maxTokens int) (*LLMClient, error) {
	if key == "" {
		return nil, fmt.Errorf("key 为空")
	}
	if model == "" {
		model = "DeepSeek-V4.1-Flash"
	}
	if maxTokens <= 0 {
		maxTokens = 2048
	}
	return &LLMClient{
		BaseURL:   base,
		APIKey:    key,
		Model:     model,
		MaxTokens: maxTokens,
		Timeout:   45 * time.Second, // 大脑要快：45s 上限（正常 2-5s）
		HTTP:      &http.Client{Timeout: 45 * time.Second},
		Fast:      true,
	}, nil
}

func NewLLMClient(model string, maxTokens int) (*LLMClient, error) {
	key := os.Getenv("DEEPSEEK_API_KEY")
	if key == "" {
		key = os.Getenv("LLM_API_KEY") // 通用变量名，换提供商时用这个
	}
	if key == "" {
		return nil, fmt.Errorf("未设置环境变量 DEEPSEEK_API_KEY 或 LLM_API_KEY（export 后重试；key 不会被写入任何文件）")
	}
	base := os.Getenv("DEEPSEEK_BASE_URL")
	if base == "" {
		base = "https://developer.amd.com.cn/radeon/api/v1" // 默认 AMD 开发者平台（OpenAI 兼容），可用环境变量覆盖
	}
	if model == "" {
		model = "DeepSeek-V4.1-Flash" // AMD 平台默认生成模型；审查默认走 GLM-5.3-Flash（见 devflow.json）
	}
	if maxTokens <= 0 {
		maxTokens = 8192
	}
	timeout := 600 * time.Second // R17 默认 600s：大 max_tokens 生成 16k tokens ≈320s+，300s 必超时（2026-12-27 b2c-admin 批次实锤）
	if s := os.Getenv("DEVFLOW_TIMEOUT_SECONDS"); s != "" {
		if n, e := strconv.Atoi(s); e == nil && n > 0 {
			timeout = time.Duration(n) * time.Second
		}
	}
	return &LLMClient{
		BaseURL:   base,
		APIKey:    key,
		Model:     model,
		MaxTokens: maxTokens,
		Timeout:   timeout,
		HTTP:      &http.Client{Timeout: timeout},
	}, nil
}

// Chat 发起一次会话（system+user），自动重试 429/5xx；
// 输出被 max_tokens 截断（finish_reason=length）时自动续写拼接（最多 4 段），
// 对调用方透明：内容合并、token 账合并、finish_reason 取最后一次。
// （2026-12-22 购物车实测：8 接口规格 ≈40KB 代码，单次 8192 tokens 必截断——续写是唯一正解）
func (c *LLMClient) Chat(system, user string) (ChatResult, error) {
	var out strings.Builder
	var merged ChatResult
	t0 := time.Now()
	msgs := []chatMessage{{Role: "system", Content: system}, {Role: "user", Content: user}}

	for part := 0; ; part++ {
		reqBody, err := json.Marshal(chatRequest{Model: c.Model, Messages: msgs, MaxTokens: c.MaxTokens, Stream: false})
		if err != nil {
			return ChatResult{}, err
		}
		result, err := c.chatWithRetry(reqBody)
		if err != nil {
			return ChatResult{}, err
		}
		out.WriteString(result.Content)
		merged.PromptTokens += result.PromptTokens
		merged.CompletionTokens += result.CompletionTokens
		merged.FinishReason = result.FinishReason
		// V1.7.5：截断但零正文 = 推理型模型把输出预算全部烧在思考上（2026-12-23 audit 实测：
		// GLM-5.3-Flash 在超大输入下初始+4次续写次次零正文、合计 40060 tok）——续写无意义，立即报错
		if result.FinishReason == "length" && strings.TrimSpace(out.String()) == "" {
			return ChatResult{}, fmt.Errorf("模型被截断且零正文：思考耗尽全部输出预算（合计 %d tok，已尝试 %d 次调用）——推理型模型+超大输入的典型症状。处置：devflow.json 换非推理档模型（audit_model 改为主力模型）或调大 max_tokens", merged.CompletionTokens, part+1)
		}
		if result.FinishReason != "length" || part >= maxContinuations {
			merged.Content = out.String()
			merged.Seconds = time.Since(t0).Seconds()
			return merged, nil
		}
		// R20：模型自报不可续——放弃该段续写，保留已合并内容（截断但无接缝错位污染）。
		// 错位拼接的文件（中段出现 import）修复成本远高于不完整文件
		if strings.Contains(result.Content, "===== CONTINUATION_FAILED =====") {
			merged.Content = out.String()
			merged.Seconds = time.Since(t0).Seconds()
			merged.FinishReason = "stop"
			return merged, nil
		}
		// 截断续写：回带已输出部分（assistant 角色）+ 末尾锚点，要求从中断处无缝继续
		// （锚点防接缝错位：2026-12-22 实测接缝曾断在字符串字面量中间）
		r := []rune(out.String())
		if len(r) > 120 {
			r = r[len(r)-120:]
		}
		msgs = append(msgs,
			chatMessage{Role: "assistant", Content: out.String()},
			chatMessage{Role: "user", Content: "你的回复被 max_tokens 截断。已输出内容的末尾 120 个字符是：\n" + string(r) + "\n请紧接上述末尾之后无缝继续输出剩余内容：禁止重复末尾片段及任何已输出内容；保持与之前完全一致的输出格式；不要添加任何解释或过渡语。若你无法从上述末尾处无缝继续（不确定中断点语义时），不要编造或重新开始输出新文件，改为一行输出 ===== CONTINUATION_FAILED ====="},
		)
	}
}

const maxContinuations = 8

func (c *LLMClient) chatWithRetry(reqBody []byte) (ChatResult, error) {
	if c.Fast {
		// 大脑模式：单次尝试，失败立即降级（不做 4 轮重试）
		result, _, err := c.once(reqBody)
		return result, err
	}
	var lastErr error
	backoffs := []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		if attempt > 0 {
			time.Sleep(backoffs[attempt-1])
		}
		result, retryable, err := c.once(reqBody)
		if err == nil {
			return result, nil
		}
		lastErr = err
		if !retryable {
			return ChatResult{}, err
		}
	}
	return ChatResult{}, fmt.Errorf("重试 %d 次后仍失败: %w", len(backoffs), lastErr)
}

func (c *LLMClient) once(reqBody []byte) (ChatResult, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(reqBody))
	if err != nil {
		return ChatResult{}, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return ChatResult{}, true, err // 网络错误可重试
	}
	defer resp.Body.Close()

	var cr chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		return ChatResult{}, resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500, fmt.Errorf("HTTP %d: 响应解析失败: %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := ""
		if cr.Error != nil {
			msg = cr.Error.Message
		}
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return ChatResult{}, retryable, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	if len(cr.Choices) == 0 {
		return ChatResult{}, true, fmt.Errorf("响应无 choices")
	}
	return ChatResult{
		Content:          cr.Choices[0].Message.Content,
		PromptTokens:     cr.Usage.PromptTokens,
		CompletionTokens: cr.Usage.CompletionTokens,
		FinishReason:     cr.Choices[0].FinishReason,
		Seconds:          0, // 由调用方计时
	}, false, nil
}
