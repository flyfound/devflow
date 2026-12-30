package main

// repair.go —— 外科手术式修复（V1.4，2026-12-22 购物车实测教训编码）
// 教训：33KB 单文件输出 + 失败即全量重写 = 高方差（修一个错引入两个新错，Flash 档尤甚）。
// 策略：带行号的编译/格式错误先做窗口局部修补（不消耗研发轮次），两轮不成再升级全量修复。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const surgicalFixSystem = `你是一名 Go 代码修复专家。你会收到：某个源文件的局部片段（每行带"行号| "前缀）、该文件的编译/格式报错、以及完整报错输出。
你的职责：只修复片段内的语法/编译错误，输出修正后的完整片段。

要求：
1. 输出格式：第一行写 === PATCH ===，随后紧跟修正后的完整片段（从片段第一行到最后一行全部输出，片段首尾未受损的上下文行必须原样保留），最后写一行 === END ===
2. 只修语法/编译错误，不改业务逻辑；只动报错位置附近，缺损的代码补全、错乱的行纠正
3. 不要输出片段之外的任何内容，不要任何解释
4. 只用 Go 标准库`

// compileErrRe 匹配 go build / go fmt 的 "路径.go:行:列: 信息" 错误行
var compileErrRe = regexp.MustCompile(`((?:[\w\-.\\/]+)\.go):(\d+):(\d+): `)

type errHit struct {
	file string
	line int
}

// parseCompileErrors 提取带行号的编译错误，按文件去重（同文件多处错一次修完），最多 max 个文件
func parseCompileErrors(output string, max int) []errHit {
	var hits []errHit
	seen := map[string]bool{}
	for _, m := range compileErrRe.FindAllStringSubmatch(output, -1) {
		f := m[1]
		if seen[f] {
			continue
		}
		seen[f] = true
		ln, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		hits = append(hits, errHit{file: f, line: ln})
		if len(hits) >= max {
			break
		}
	}
	return hits
}

// SurgicalPatch 单次手术：解析报错里的行号 → 对每个出错文件做 ±40 行窗口修补 → 重新 build/vet。
// 返回 (是否通过, 最新报错输出)。不通过时调用方可用新输出再试或升级全量修复。
func SurgicalPatch(dir string, client *LLMClient, output string) (bool, string) {
	hits := parseCompileErrors(output, 2)
	if len(hits) == 0 {
		return false, output // 无行号错误（如 undefined 符号类），外科手术不适用
	}
	patched := false
	for _, h := range hits {
		if patchOneWindow(dir, client, h.file, h.line, output) {
			patched = true
		}
	}
	if !patched {
		return false, output
	}
	res := RunBuildVet(dir)
	if res.Passed {
		return true, res.Output
	}
	return false, res.Output
}

// patchOneWindow 对单个文件的出错窗口做局部修补并拼接回写
func patchOneWindow(dir string, client *LLMClient, file string, line int, fullOutput string) bool {
	full := filepath.Join(dir, filepath.FromSlash(file))
	b, err := os.ReadFile(full)
	if err != nil {
		return false
	}
	lines := strings.Split(string(b), "\n")
	start := line - 40
	if start < 1 {
		start = 1
	}
	end := line + 40
	if end > len(lines) {
		end = len(lines)
	}
	window := numberedWindow(lines, start, end)

	user := fmt.Sprintf("文件：%s（共 %d 行）\n\n完整报错输出：\n%s\n\n出错窗口为第 %d-%d 行：\n%s\n\n请按系统要求输出修正后的完整窗口片段。",
		file, len(lines), fullOutput, start, end, window)
	res, err := client.Chat(surgicalFixSystem, user)
	if err != nil {
		fmt.Printf("  🩹 局部修补调用失败: %v\n", err)
		return false
	}
	patch, ok := extractPatch(res.Content)
	if !ok {
		fmt.Printf("  🩹 %s：局部修补未返回可解析片段，升级全量修复\n", file)
		return false
	}
	newLines := spliceWindow(lines, start, end, patch)
	if err := osWriteFile(full, []byte(strings.Join(newLines, "\n")), 0o644); err != nil {
		return false
	}
	fmt.Printf("  🩹 已局部修补 %s [第 %d-%d 行]（片段 %d 行 → %d 行）\n", file, start, end, end-start+1, len(strings.Split(strings.TrimRight(patch, "\n"), "\n")))
	return true
}

// numberedWindow 渲染带行号的窗口片段
func numberedWindow(lines []string, start, end int) string {
	var sb strings.Builder
	for i := start; i <= end; i++ {
		fmt.Fprintf(&sb, "%4d| %s\n", i, lines[i-1])
	}
	return sb.String()
}

// spliceWindow 用修补片段替换 [start..end] 行（按行号替换，允许行数增减）
func spliceWindow(lines []string, start, end int, patch string) []string {
	patchLines := strings.Split(strings.TrimRight(patch, "\n"), "\n")
	out := make([]string, 0, len(lines)-(end-start+1)+len(patchLines))
	out = append(out, lines[:start-1]...)
	out = append(out, patchLines...)
	out = append(out, lines[end:]...)
	return out
}

// extractPatch 从模型回复中提取 === PATCH === ... === END === 片段（容忍顺手加的代码围栏）
func extractPatch(content string) (string, bool) {
	i := strings.Index(content, "=== PATCH ===")
	if i < 0 {
		return "", false
	}
	body := content[i+len("=== PATCH ==="):]
	if j := strings.Index(body, "=== END ==="); j >= 0 {
		body = body[:j]
	}
	body = strings.TrimSpace(body)
	ls := strings.Split(body, "\n")
	if len(ls) >= 2 {
		first := strings.TrimSpace(ls[0])
		last := strings.TrimSpace(ls[len(ls)-1])
		if strings.HasPrefix(first, "```") && last == "```" {
			body = strings.TrimSpace(strings.Join(ls[1:len(ls)-1], "\n"))
		}
	}
	if body == "" {
		return "", false
	}
	return body, true
}
