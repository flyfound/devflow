package main

// audit.go —— 独立审查 Agent（零共享上下文：只喂冻结规格+最终代码+最终测试）

import (
	"fmt"
	"path/filepath"
	"strings"
)

func cmdAudit(dir string) error {
	state, err := loadState(dir)
	if err != nil {
		return err
	}
	if state.FrozenBaseline == "" || !state.Build.Green {
		return fmt.Errorf("审查前置条件不满足：需先完成 design→approve→build（当前 green=%v）", state.Build.Green)
	}
	cfg := loadConfig(dir)
	// V1.8 可选流程：pipeline.audit=false 时跳过（人工可选，不视为错误）
	if !cfg.StageOn("audit") {
		fmt.Println("⏭️ 已按 devflow.json pipeline.audit=false 跳过独立审查（人工选择）")
		return nil
	}
	auditModel := cfg.AuditModel
	if auditModel == "" {
		auditModel = cfg.Model
	}
	client, err := NewLLMClient(auditModel, cfg.MaxTokens)
	if err != nil {
		return err
	}
	spec := mustRead(filepath.Join(dir, state.FrozenBaseline))
	target := filepath.Join(dir, devDir)
	impl := snapshotCode(target)
	tests := lastTestOutput(target)

	fmt.Printf("▶ 独立审查会话（零共享上下文，模型 %s）...\n", auditModel)
	result, err := client.Chat(auditSystem, fmt.Sprintf(auditUserTpl, spec, impl, tests))
	if err != nil {
		return err
	}
	recordCall(state, "audit", 1, result)
	// V1.7.5：空正文守卫——绝不写空报告/假判定进 state（2026-12-23 实测教训）
	if strings.TrimSpace(result.Content) == "" {
		return fmt.Errorf("审查模型返回空正文（输入 %d tok / 输出 %d tok）——已阻止写入空报告。处置：devflow.json 的 audit_model 换非推理档模型", result.PromptTokens, result.CompletionTokens)
	}
	path := filepath.Join(dir, "03-验证", "审查报告.md")
	if err := osWriteFile(path, []byte(result.Content), 0o644); err != nil {
		return err
	}
	verdict := parseVerdict(result.Content)
	state.AuditVerdict = verdict
	state.Stage = "audited"
	saveState(dir, state)

	fmt.Printf("✅ 审查报告已存: %s\n判定: %s（输入 %d tok / 输出 %d tok）\n", path, verdict, result.PromptTokens, result.CompletionTokens)
	if w := truncateWarning(result, "审查报告", cfg.MaxTokens); w != "" {
		fmt.Println(w)
	}
	return nil
}

// parseVerdict 从审查报告提取放行判定
func parseVerdict(report string) string {
	for _, line := range strings.Split(report, "\n") {
		t := strings.TrimSpace(line)
		if strings.Contains(t, "建议放行：是") || strings.Contains(t, "建议放行: 是") {
			return "建议放行：是"
		}
		if strings.Contains(t, "建议放行：否") || strings.Contains(t, "建议放行: 否") {
			return "建议放行：否"
		}
	}
	return "未给出明确判定"
}
