package main

// state.go —— 项目状态机 + token 账 + 配置
// 会话隔离由编排器强制：每个 agent 只收到指定工件，不靠自觉

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type MysqlConf struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"pass"`
	Database string `json:"database"`
}

type RedisConf struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Password string `json:"pass"`
	DB       int    `json:"db"`
}

type Config struct {
	Model         string       `json:"model"`           // deepseek-chat / deepseek-reasoner
	AuditModel    string       `json:"audit_model"`     // 审查阶段用第二家模型（第二意见，防同模型合谋）；空=同 Model
	MaxTokens     int          `json:"max_tokens"`      // 单次输出上限（防截断；超长任务拆调用）
	MaxImplRounds int          `json:"max_impl_rounds"` // 实现修复轮上限
	MaxTestRounds int          `json:"max_test_rounds"` // 测试修复轮上限
	Race          bool         `json:"race"`            // go test 是否加 -race（无 gcc 环境可关）
	MutateCount   int          `json:"mutate_count"`    // 弄坏变红试验次数
	Framework     string       `json:"framework"`       // stdlib(默认) / goframe——研发产出项目的框架标准（V1.7）
	Mysql         MysqlConf    `json:"mysql"`           // 项目数据库连接（生成 config.yaml；host 为空则不生成）
	Redis         RedisConf    `json:"redis"`           // 项目 Redis 连接（同上）
	DDLSpec       string       `json:"ddl_spec"`        // V1.8：建表规范文件路径（相对项目目录）——设计产存储节、研发按规范建表
	PromptExtra   string       `json:"prompt_extra"`    // V1.8：项目级额外约束，追加到 design/impl/test 提示词——改配置即二次调整逻辑
	Pipeline      PipelineConf `json:"pipeline"`        // V1.8：阶段开关（可选流程）
}

// PipelineConf 阶段开关：指针 bool——nil=默认开，显式 false=跳过该阶段（V1.8 可选流程）
type PipelineConf struct {
	Audit  *bool `json:"audit"`
	Mutate *bool `json:"mutate"`
}

// StageOn 阶段是否启用（未配置=开）
func (c Config) StageOn(name string) bool {
	var p *bool
	switch name {
	case "audit":
		p = c.Pipeline.Audit
	case "mutate":
		p = c.Pipeline.Mutate
	default:
		return true
	}
	return p == nil || *p
}

func defaultConfig() Config {
	// 默认指向 AMD 开发者平台（2026-12-22 实测验证：OpenAI 兼容、多模型、低成本）
	return Config{Model: "DeepSeek-V4.1-Flash", AuditModel: "GLM-5.3-Flash", MaxTokens: 8192, MaxImplRounds: 3, MaxTestRounds: 3, Race: true, MutateCount: 5, Framework: "stdlib"}
}

type CallRecord struct {
	Stage            string  `json:"stage"` // design/impl/implfix/tests/testfix/audit
	Round            int     `json:"round"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	Seconds          float64 `json:"seconds"`
	FinishReason     string  `json:"finish_reason"`
	At               string  `json:"at"`
}

type BuildStats struct {
	Green      bool   `json:"green"`
	FrontendOK bool   `json:"frontend_ok"` // V1.8：goframe 轮前端产物契约校验通过
	Coverage   string `json:"coverage"`
	ImplRounds int    `json:"impl_rounds"`
	TestRounds int    `json:"test_rounds"`
}

type MutateStats struct {
	Total    int `json:"total"`
	Killed   int `json:"killed"`
	Survived int `json:"survived"`
}

type State struct {
	Stage          string       `json:"stage"` // init/design/approved/build/verified/audited
	SpecVersions   []string     `json:"spec_versions"`
	FrozenBaseline string       `json:"frozen_baseline"`
	Build          BuildStats   `json:"build"`
	Mutate         MutateStats  `json:"mutate"`
	AuditVerdict   string       `json:"audit_verdict"`
	Calls          []CallRecord `json:"calls"`
	HistoryCalls   int          `json:"history_calls"` // V1.7.6：历次 build 重跑归档的调用数（账不混轮次）
}

func statePath(dir string) string  { return filepath.Join(dir, "state.json") }
func configPath(dir string) string { return filepath.Join(dir, "devflow.json") }

func loadState(dir string) (*State, error) {
	b, err := os.ReadFile(statePath(dir))
	if err != nil {
		return nil, fmt.Errorf("读取 state.json 失败: %w（先执行 devflow init）", err)
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("state.json 解析失败: %w", err)
	}
	return &s, nil
}

func saveState(dir string, s *State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(statePath(dir), b, 0o644)
}

func loadConfig(dir string) Config {
	cfg := defaultConfig()
	if b, err := os.ReadFile(configPath(dir)); err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	return cfg
}

func saveConfig(dir string, cfg Config) error {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return os.WriteFile(configPath(dir), b, 0o644)
}

// recordCall 记录一次模型调用的账目
// archiveLedger V1.7.6：build 重跑前把当前调用账归档进 HistoryCalls（报告账目只算本轮）
func archiveLedger(s *State) {
	s.HistoryCalls += len(s.Calls)
	s.Calls = nil
}

func recordCall(s *State, stage string, round int, r ChatResult) {
	s.Calls = append(s.Calls, CallRecord{
		Stage: stage, Round: round,
		PromptTokens: r.PromptTokens, CompletionTokens: r.CompletionTokens,
		Seconds: r.Seconds, FinishReason: r.FinishReason,
		At: time.Now().Format("2006-01-02 15:04:05"),
	})
}

// totalTokens 汇总 token 账
func totalTokens(s *State) (in, out int) {
	for _, c := range s.Calls {
		in += c.PromptTokens
		out += c.CompletionTokens
	}
	return
}

// truncateWarning 输出被截断时给出行动建议（盲测教训：4095 上限导致测试文件残缺）
func truncateWarning(r ChatResult, what string, maxTokens int) string {
	if r.FinishReason == "length" {
		return fmt.Sprintf("⚠️ %s 的输出被 max_tokens(%d) 截断（finish_reason=length）——产出可能不完整，建议调小任务粒度或在 devflow.json 调大 max_tokens", what, maxTokens)
	}
	return ""
}
