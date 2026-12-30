package main

// report.go —— 汇总流水线报告（阶段、轮次、token 账、判定）

import (
	"fmt"
	"path/filepath"
)

func cmdReport(dir string) error {
	state, err := loadState(dir)
	if err != nil {
		return err
	}
	cfg := loadConfig(dir)
	inTok, outTok := totalTokens(state)

	callsByStage := map[string]int{}
	for _, c := range state.Calls {
		callsByStage[c.Stage]++
	}

	rpt := fmt.Sprintf(`# devflow 流水线报告

**项目**: %s
**生成时间**: %s
**模型**: %s（max_tokens=%d）

## 流水线状态

| 阶段 | 状态 |
|---|---|
| 规格（design） | %d 版 |
| 人工批准（approve） | %s |
| 研发循环（build） | green=%v, 覆盖率 %s, 实现 %d 轮 + 测试 %d 轮, 前端 %s |
| 弄坏变红（mutate） | %s |
| 独立审查（audit） | %s |

**当前阶段**: %s

## Token 账

| 阶段 | 调用次数 |
|---|---|
| design | %d |
| impl/implfix | %d |
| tests/testfix | %d |
| audit | %d |
| **合计** | **%d 次调用，输入 %d tok，输出 %d tok** |

## 关键工件

- 冻结基线: %s
- 研发产物: %s/
- 验证记录: 03-验证/（根因清单、失败现场、弄坏变红记录、审查报告）

## 判读要点

1. approve 环节的审查意见轮数 = 设计质量的直接反馈（0 次退回反而可疑）
2. impl/test 修复轮次高 → 检查冻结规格是否把错误码优先级、响应契约钉死
3. mutate 存活 > 0 → 补测试，而不是改源码
4. audit 判定"否" → 对照审查报告逐条整改，不要绕过
`, dir, nowStr(), cfg.Model, cfg.MaxTokens,
		len(state.SpecVersions),
		boolYN(state.FrozenBaseline != ""),
		state.Build.Green, emptyDash(state.Build.Coverage), state.Build.ImplRounds, state.Build.TestRounds, feCell(cfg, state),
		mutateCell(cfg, state), emptyDash(auditCell(cfg, state)),
		state.Stage,
		callsByStage["design"], callsByStage["impl"]+callsByStage["implfix"], callsByStage["tests"]+callsByStage["testfix"], callsByStage["audit"],
		len(state.Calls), inTok, outTok,
		emptyDash(state.FrozenBaseline), devDir)

	// V1.7.6：历史重跑归档透明化（账不混轮次）
	if state.HistoryCalls > 0 {
		rpt += fmt.Sprintf("\n> 账目口径：以上为最近一次 build 重跑以来的调用；此前重跑已归档 %d 次调用（见 state.json history_calls）。\n", state.HistoryCalls)
	}

	path := filepath.Join(dir, "报告.md")
	if err := osWriteFile(path, []byte(rpt), 0o644); err != nil {
		return err
	}
	fmt.Printf("✅ 报告已生成: %s\n", path)
	return nil
}

// feCell V1.8：goframe 轮前端产物校验状态（stdlib 轮显示"—"）
func feCell(cfg Config, state *State) string {
	if cfg.Framework != "goframe" {
		return "—"
	}
	if state.Build.FrontendOK {
		return "通过"
	}
	return "未通过"
}

// mutateCell/auditCell V1.8：阶段被 pipeline 配置关闭时如实显示"跳过"而非空白
func mutateCell(cfg Config, state *State) string {
	if !cfg.StageOn("mutate") {
		return "已跳过（pipeline 配置）"
	}
	return fmt.Sprintf("击杀 %d / %d（存活 %d）", state.Mutate.Killed, state.Mutate.Total, state.Mutate.Survived)
}

func auditCell(cfg Config, state *State) string {
	if !cfg.StageOn("audit") {
		return "已跳过（pipeline 配置）"
	}
	return state.AuditVerdict
}

func boolYN(b bool) string {
	if b {
		return "是"
	}
	return "否"
}

func emptyDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
