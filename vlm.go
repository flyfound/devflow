package main

// vlm.go —— r32：现场截图 VLM 转写（指挥台闭环的关键一环）
//
// 流程：用户在工作台发截图+文字 → VLM（多模态模型）转写截图内容为文字现场
// → 文字+现场一起写入人工指令.md → 修复轮注入模型上下文 → 管道自愈接手。
// 纯文本主模型无需改动——多模态能力由端点的 VLM 模型承担。

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// pickVLMModel —— 从端点模型列表里自动挑一个多模态模型（关键词探测，取第一个命中）
func pickVLMModel(models []string) string {
	// r40 第一优先级：端点元数据 vision:true（官方标注图像输入，不靠名字猜）
	// 优先大上下文的：DeepSeek-V4.1-Flash(1M) > Qwen4(1M) > MiMo(1M) > MiniCPM-V-35B > 其余
	pref := []string{"deepseek", "qwen4", "mimo", "minicpm-v-4.7-35", "glimmer", "gemma", "hy4"}
	for _, key := range pref {
		for _, m := range models {
			if lastModelVision != nil && lastModelVision[m] && strings.Contains(strings.ToLower(m), key) {
				return m
			}
		}
	}
	for _, m := range models {
		if lastModelVision != nil && lastModelVision[m] {
			return m
		}
	}
	// r40 第二优先级：AMD 官方目录已知视觉模型白名单（端点元数据缺失时兜底）
	// 官方目录 2026-12：这些模型 architecture.input_modalities 含 image
	knownVision := []string{"deepseek-v4.1", "qwen4-35b", "mimo-v2.6", "minicpm-v", "gemma-4", "hy4.1", "glimmer", "qwen3.8-27b"}
	for _, key := range knownVision {
		for _, m := range models {
			if strings.Contains(strings.ToLower(m), key) {
				return m
			}
		}
	}
	pats := []string{
		`(?i)vlm`, `(?i)\bvl\b`, `(?i)vision`, `(?i)4o`,
		`(?i)qwen.*vl`, `(?i)qwen[0-9.]*-v[lb]`, `(?i)gemini`, `(?i)gpt-4`, `(?i)glm-4v`,
		`(?i)muse`, `(?i)internvl`, `(?i)doubao.*vision`, `(?i)glm-[0-9.]+v`,
		`(?i)llava`, `(?i)pixtral`, `(?i)step-1v`, `(?i)hunyuan.*vision`, `(?i)ernie.*v[46]`,
	}
	for _, p := range pats {
		re := regexp.MustCompile(p)
		for _, m := range models {
			if re.MatchString(m) {
				return m
			}
		}
	}
	// r38 兜底：端点模型名匹配不上任何模式时，可用 DEVFLOW_VLM_MODEL 手动指定
	if v := os.Getenv("DEVFLOW_VLM_MODEL"); v != "" {
		return v
	}
	return ""
}

// vlmTranscribe —— 调多模态模型转写截图（OpenAI 兼容 image_url 格式），返回文字现场
// r48 关键修复：参数原名 imageB64 但调用方传的是原始字节——string(imageB64) 直接把
// PNG 二进制拼进 data URI，从未做过 base64 编码（沙箱假端点不校验所以一直没暴露；
// 真实端点 HTTP 400 "Invalid base64 data"）。现在函数内部显式编码。
func vlmTranscribe(base, key, model string, imageData []byte, mime string) (string, error) {
	if base == "" || key == "" || model == "" {
		return "", fmt.Errorf("VLM 未就绪（端点/key/模型缺一不可）")
	}
	uri := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(imageData)
	reqBody, _ := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]any{{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": "识别这张软件截图的全部关键信息。\n- 如是报错/日志/代码：逐字提取原文（错误提示、代码行、日志行、文件名与行号）。\n- 如是参考图/设计图/别的产品界面：描述界面布局、功能模块、每个交互元素、期望行为（这张图是用户想借鉴的功能样子）。\n- 第一行标注类型：【报错现场】或【参考设计】。\n- 只输出事实内容本身，不要给建议。"},
				{"type": "image_url", "image_url": map[string]string{"url": uri}},
			},
		}},
		"max_tokens": 4096,
		"stream":     false,
	})
	client := &http.Client{Timeout: 120 * time.Second}
	req, _ := http.NewRequest(http.MethodPost, strings.TrimRight(base, "/")+"/chat/completions", bytes.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Choices) == 0 {
		clip := string(body)
		if len(clip) > 200 {
			clip = clip[:200]
		}
		return "", fmt.Errorf("VLM 响应异常（HTTP %d）：%s", resp.StatusCode, clip)
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
}

// vlmCandidates —— r42：转写重试链候选清单（按优先序，r50 起最多 5 个）。
// 顺序 = r50 负载实测优先序（空闲 VLM 优先）> 官方目录白名单 > 关键词表。
func vlmCandidates(models []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(m string) {
		// r50：候选上限 3→5——用户要求"每个功能至少两个备份"，且转写候选不能全是满载模型
		if m != "" && !seen[m] && len(out) < 5 {
			seen[m] = true
			out = append(out, m)
		}
	}
	// r50 优先序按 AMD Token Factory 实测负载重排（用户 14:45 目录截图）：
	// 空闲 VLM 优先（Hy4.1-flash 24%→MiniCPM-V-35B 3%→Qwen3.8-27B 37%→Gemma-4 35%），
	// 再排繁忙的（DeepSeek-V4.1 80%→Qwen4-35B 55%）——之前全是 Busy/满载导致 3 候选全 400
	pref := []string{"hy4", "minicpm-v-4.7-35", "qwen3.8-27b", "gemma", "deepseek", "qwen4", "mimo", "glimmer", "minicpm-v-4.7-1b"}
	for _, key := range pref {
		for _, m := range models {
			if lastModelVision != nil && lastModelVision[m] && strings.Contains(strings.ToLower(m), key) {
				add(m)
			}
		}
	}
	for _, m := range models {
		if lastModelVision != nil && lastModelVision[m] {
			add(m)
		}
	}
	// 官方目录白名单
	knownVision := []string{"hy4.1", "minicpm-v-4.7-35b", "qwen3.8-27b", "gemma-4", "deepseek-v4.1", "qwen4-35b", "mimo-v2.6", "glimmer", "minicpm-v"}
	for _, key := range knownVision {
		for _, m := range models {
			if strings.Contains(strings.ToLower(m), key) {
				add(m)
			}
		}
	}
	return out
}
