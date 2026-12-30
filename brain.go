package main

// brain.go —— r33：调度大脑（聊天框的全局决策层）
//
// 用户诉求：右侧控制台不该是写死的关键词路由，而是一个看得见全局状态的"大脑"——
// 发什么都能被理解：指挥运行、停止、排队修复、写审查意见、纯提问。
//
// 实现：聊天消息 → 构造全局状态快照（阶段进度/运行状态/下一阶段/最近日志）
// → 主模型 LLM 输出 JSON 决策 → serve 执行 → bot 消息回话。
// 降级链：大脑失败 → 现有关键词路由 → 存档（永不卡死）。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// osGetenvDefault —— 环境变量缺省值
func osGetenvDefault(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type brainDecision struct {
	Action  string `json:"action"`  // run_stage/stop/queue_note/review_note/answer/archive
	Stage   string `json:"stage"`   // run_stage 用：design/build/audit/mutate/report
	Text    string `json:"text"`    // queue_note/review_note/answer 用
	Reply   string `json:"reply"`   // 给用户的中文一句话解释
	Proceed bool   `json:"proceed"` // 原始指令文本是否按原样传递（含截图现场时 false）
}

// brainSystemPrompt —— 大脑系统提示词：全局状态 + 动作集 + 输出格式
func brainSystemPrompt(snap string) string {
	return `你是 devflow 研发流水线工作台的调度大脑。用户通过聊天框指挥你，你根据全局状态决定执行什么动作。

## 当前全局状态
` + snap + `

## 你可以输出的动作（严格 JSON，不要多余文字）
{"action":"run_stage","stage":"design|build|audit|mutate|report","reply":"一句话"}
{"action":"stop","reply":"一句话"}
{"action":"queue_note","text":"原样保留用户指令文字","reply":"一句话"}
{"action":"review_note","text":"原样保留用户指令文字","reply":"一句话"}
{"action":"answer","text":"给用户的回答","reply":"与 text 相同"}
{"action":"archive","reply":"一句话"}

## 判断规则
- 用户想继续/跑起来/开始下一步 → 若空闲：run_stage（stage 用状态里算好的 next_stage）；若运行中：queue_note
- 用户想停止/别跑了 → stop
- 用户报错误/提修复要求/现场截图 → queue_note（运行中立即排队；空闲时也排队，作为下次修复轮材料）
- 用户提规格/验收标准/流程意见 → review_note
- 用户提问或闲聊 → answer（基于全局状态诚实回答，不懂就说不懂）
- 不确定 → queue_note（宁可靠谱排队，不要错误执行）

## 回话质量要求（用户明确要求：不要只说"已排队"这种空话）
- 若消息含【截图解读（VLM）】标记：说明用户附了截图且已转写成文字（r42 起标记统一为此格式；旧消息可能是【截图现场（VLM 转写）】，同样算有截图）。reply 必须①先用一句话解读转写内容的本质——报错图引用具体报错关键词/文件名/行号，参考设计图描述界面布局与功能模块，②说明处置（已排队给哪个修复轮/需要用户补充什么），让用户看到你真的读懂了截图
- 若用户提到"截图/报错/错误"但消息里既没有【截图解读（VLM）】也没有【截图现场】：reply 里提醒用户点输入框旁的 📎 按钮附上截图，否则修复轮拿不到现场
- queue_note 的 reply 要引用用户指令的关键内容（至少前 20 字），证明你理解了
- reply 一律中文、简短、说清楚你做了什么`
}

// brainDecide —— 调主模型出决策；失败返回 error（调用方降级）
// r44：GLM-5.3-Flash 是思考型模型 + AMD 端点偏慢，45s 必超时（2026-12-29 实锤：连续
// "context deadline exceeded"）→ r45 放宽到 600s（用户要求"1 小时内"；大脑本身已是
// 后台 goroutine，HTTP 立即返回，用户不用盯着等——超时上限只影响何时降级）。
// 超时自动重试一次再降级。
func brainDecide(snap, userText string) (*brainDecision, error) {
	byokMu.Lock()
	base, key, model := byokBase, byokKey, byokModel
	byokMu.Unlock()
	if base == "" || key == "" {
		return nil, fmt.Errorf("大脑未就绪（未配置端点/key）")
	}
	_ = model
	model = osGetenvDefault("DEVFLOW_BRAIN_MODEL", "GLM-5.3-Flash") // 大脑固定第二意见模型（用户 2026-12-28 指定）
	// 大脑记忆：决策前先读项目里的决策日志（用户可自行删除 00-大脑/ 目录）
	memPdir := pdirOf(snap)
	snap = brainMemoryPrefix(memPdir) + snap
	brainTimeout := 600 * time.Second // r45：600s（可用环境变量覆盖，最大 3600s）
	if v := osGetenvDefault("DEVFLOW_BRAIN_TIMEOUT", "600"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n >= 15 && n <= 3600 {
			brainTimeout = time.Duration(n) * time.Second
		}
	}
	// r49：max_tokens 2048→8192——GLM-5.3-Flash 思考型模型 2048 全被思考吃掉，
	// 正文 JSON 没输出就被截断（14:22 实锤"思考耗尽全部输出预算"），必降级
	// r50：大脑候选链——AMD 端点 At capacity 91% 满载（用户 14:43 截图实锤）单模型扛不住，
	// 候选逗号分隔（r50.2 按 14:45 目录负载实测扩到 3 个：GLM-5.3-Flash 91% 满载 →
	// DeepSeek-V4.1-Flash 80% Busy → Qwen3.8-Flash-Next 42% Idle·FAST·262K 思考型），
	// 一个失败/截断/解析失败自动换下一个，全部失败才走关键词兜底——与 📸 VLM 转写重试链同构
	candStr := osGetenvDefault("DEVFLOW_BRAIN_MODEL", "GLM-5.3-Flash,DeepSeek-V4.1-Flash,Qwen3.8-Flash-Next")
	cands := strings.Split(candStr, ",")
	var lastErr error
	for ci, cm := range cands {
		cm = strings.TrimSpace(cm)
		if cm == "" {
			continue
		}
		pushLog("🧠 大脑候选 %d/%d：%s", ci+1, len(cands), cm)
		cli, err := NewLLMClientWith(cm, base, key, 8192)
		if err != nil {
			lastErr = err
			continue
		}
		cli.Timeout = brainTimeout
		cli.HTTP.Timeout = brainTimeout
		res, err := cli.Chat(brainSystemPrompt(snap), userText)
		if err != nil {
			lastErr = err
			pushLog("🧠 %s 调用失败：%v——换下一个候选", cm, truncateRunes(err.Error(), 120))
			continue
		}
		out := extractJSON(res.Content)
		var d brainDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			lastErr = fmt.Errorf("%s 输出无法解析（可能截断）: %s", cm, truncateRunes(res.Content, 100))
			pushLog("🧠 %s 输出解析失败——换下一个候选", cm)
			continue
		}
		switch d.Action {
		case "run_stage", "stop", "queue_note", "review_note", "answer", "archive":
		default:
			lastErr = fmt.Errorf("%s 未知动作 %q", cm, d.Action)
			pushLog("🧠 %s 输出未知动作 %q——换下一个候选", cm, d.Action)
			continue
		}
		appendBrainLog(memPdir, userText, &d) // r44：决策落盘（项目记忆）
		return &d, nil
	}
	return nil, lastErr
}

// brainMemory —— r44：大脑的项目内持久记忆（00-大脑/ 目录，用户可自行删除）。
// 决策每次落盘 append；决策前读最近几条进快照——大脑"知道自己之前做过什么"，
// 这是"自主思考"的记忆基础。目录放项目里而非全局：跟着项目走、用户看得见、删了无副作用。
const brainMemDir = "00-大脑"

// pdirOf —— 从快照首行「- 项目：xxx」反查项目目录
func pdirOf(snap string) string {
	for _, line := range strings.Split(snap, "\n") {
		if strings.HasPrefix(line, "- 项目：") {
			name := strings.TrimSpace(strings.TrimPrefix(line, "- 项目："))
			if name != "" && name != "未知" {
				return filepath.Join(serveRoot(), filepath.Base(name))
			}
		}
	}
	return ""
}

// appendBrainLog —— 写决策日志；pdir 为空时跳过（无项目上下文的闲聊不记）
func appendBrainLog(pdir, userText string, d *brainDecision) {
	if pdir == "" {
		return
	}
	if err := os.MkdirAll(filepath.Join(pdir, brainMemDir), 0o755); err != nil {
		return
	}
	line := fmt.Sprintf("## %s · %s\n- 指令：%s\n- 回复：%s\n",
		time.Now().Format("01-02 15:04:05"), d.Action, truncateRunes(strings.TrimSpace(userText), 60), truncateRunes(strings.TrimSpace(d.Reply), 120))
	f, err := os.OpenFile(filepath.Join(pdir, brainMemDir, "决策日志.md"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}

// brainMemoryPrefix —— 读决策日志最近 8 条作为快照前缀（大脑自我记忆）
func brainMemoryPrefix(pdir string) string {
	if pdir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(pdir, brainMemDir, "决策日志.md"))
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		return ""
	}
	lines := strings.Split(string(b), "\n")
	// 收集最后 8 条「## 」开头的条目（每条 3 行）
	var entries []string
	for i := 0; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "## ") {
			end := i + 3
			if end > len(lines) {
				end = len(lines)
			}
			entries = append(entries, strings.Join(lines[i:end], " | "))
			if len(entries) > 8 {
				entries = entries[len(entries)-8:]
			}
		}
	}
	if len(entries) == 0 {
		return ""
	}
	return "- 🧠 大脑近期决策（来自 00-大脑/决策日志.md，最旧→最新）：\n" +
		strings.Join(entries, "\n") + "\n"
}

// extractJSON —— 从模型输出里抠第一个 {...} JSON 块（容忍 ```json 围栏/前后废话）
func extractJSON(s string) string {
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}

// brainSnapshot —— 全局状态快照（大脑的眼睛）
func brainSnapshot(proj string) string {
	pdir := filepath.Join(serveRoot(), proj)
	next, nextErr := calcNextStage(pdir)
	serveMu.Lock()
	busy := runningStage != ""
	running := runningStage + " " + runningProj
	serveMu.Unlock()
	stage, frozen := "", ""
	buildGreen, mTotal, mKilled := false, 0, 0
	if b, err := os.ReadFile(filepath.Join(pdir, "state.json")); err == nil {
		var st map[string]any
		if json.Unmarshal(b, &st) == nil {
			stage, _ = st["stage"].(string)
			fb, _ := st["frozen_baseline"].(string)
			frozen = fb
			if bm, ok := st["build"].(map[string]any); ok {
				bg, _ := bm["green"].(bool)
				buildGreen = bg
			}
			if mm, ok := st["mutate"].(map[string]any); ok {
				t, _ := mm["total"].(float64)
				k, _ := mm["killed"].(float64)
				mTotal, mKilled = int(t), int(k)
			}
		}
	}
	hasSpec := hasSpec(pdir)
	s := fmt.Sprintf("- 项目：%s\n- 当前状态：%s\n- 运行中：%s\n- 基线冻结：%s\n- 下一阶段：%s",
		proj,
		map[bool]string{true: "有任务运行中", false: "空闲"}[busy],
		map[bool]string{true: running, false: "无"}[busy],
		map[bool]string{true: "已冻结", false: "未冻结"}[frozen != ""],
		func() string {
			if nextErr != nil {
				return "未知（无 state.json——可能需要先上传项目/init）"
			}
			return next
		}())
	if stage != "" {
		s += fmt.Sprintf("\n- 阶段标记：%s（build 绿：%v；mutate：%d/%d）", stage, buildGreen, mKilled, mTotal)
	}
	s += fmt.Sprintf("\n- 已有规格可修订：%v\n- 最近日志：\n%s", hasSpec, recentLogLines(3))
	// r41：构建失败现场自动入上下文——现场文件已在项目里，大脑不该等用户贴图
	if fb, err := os.ReadFile(filepath.Join(pdir, "03-验证", "构建失败现场.md")); err == nil && len(bytes.TrimSpace(fb)) > 0 {
		clip := fb
		if len(clip) > 2400 { // 约 800 汉字——够定位最近一轮失败，不撑爆大脑上下文
			clip = clip[:2400]
		}
		s += fmt.Sprintf("\n- ⚠ 构建失败现场（03-验证/构建失败现场.md 节选，红字报错原文在此）：\n%s", string(clip))
	}
	return s
}

// recentLogLines —— 最近 N 条日志文本（大脑快照用）
func recentLogLines(n int) string {
	logMu.Lock()
	defer logMu.Unlock()
	start := len(logRing) - n
	if start < 0 {
		start = 0
	}
	var sb strings.Builder
	for _, l := range logRing[start:] {
		sb.WriteString("- " + l + "\n")
	}
	return sb.String()
}
