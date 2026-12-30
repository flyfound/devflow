package main

// design.go —— 设计 Agent（需求→规格）+ 人工批准门（冻结基线）
// 流程：design 产规格 v1 → 人工审查（写审查意见.md）→ design 自动修订 vN → approve 批准冻结

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func cmdDesign(dir string) error {
	state, err := loadState(dir)
	if err != nil {
		return err
	}
	if state.FrozenBaseline != "" {
		return fmt.Errorf("基线已冻结（%s），不可再改规格；如需变更请走新一轮 design/init", state.FrozenBaseline)
	}
	reqPath := filepath.Join(dir, "00-输入", "需求原始描述.md")
	req, err := os.ReadFile(reqPath)
	if err != nil {
		return fmt.Errorf("读取需求失败: %w（先编辑 %s）", err, reqPath)
	}
	cfg := loadConfig(dir)
	client, err := NewLLMClient(cfg.Model, cfg.MaxTokens)
	if err != nil {
		return err
	}

	// 已有规格 + 存在审查意见 → 修订模式
	意见Path := filepath.Join(dir, "01-设计", "审查意见.md")
	var user, stage string
	var version int
	latest := latestSpec(state)
	if latest != "" {
		opinion, oerr := os.ReadFile(意见Path)
		if oerr != nil || len(strings.TrimSpace(string(opinion))) == 0 {
			return fmt.Errorf("已存在规格 %s：请先人工审查并写入 01-设计/审查意见.md，再运行 devflow design 修订", latest)
		}
		version = len(state.SpecVersions) + 1
		stage = "design"
		user = fmt.Sprintf(designReviseUserTpl, latest, mustRead(filepath.Join(dir, latest)), string(opinion), string(req))
	} else {
		version = 1
		stage = "design"
		user = "【验收操典模板】\n\n" + ritualTemplate + "\n--------------------\n\n【产品需求原话】\n\n" + string(req)
	}

	// V1.8：项目级注入——建表规范（设计必须产存储设计节）+ prompt_extra（改配置即二次调整逻辑）
	if extra := projectPromptAppendix(cfg, dir); extra != "" {
		user += extra
	}
	fmt.Printf("▶ 设计会话（v%d，模型 %s）...\n", version, cfg.Model)
	result, err := client.Chat(designSystem, user)
	if err != nil {
		return err
	}
	recordCall(state, stage, version, result)
	specPath := fmt.Sprintf("01-设计/规格-v%d.md", version)
	if err := osWriteFile(filepath.Join(dir, specPath), []byte(result.Content), 0o644); err != nil {
		return err
	}
	state.SpecVersions = append(state.SpecVersions, specPath)

	// 修订成功后归档本轮审查意见，避免重复消费
	if latest != "" {
		_ = os.Rename(意见Path, filepath.Join(dir, "01-设计", fmt.Sprintf("审查意见-已处理-%d.md", time.Now().Unix())))
	}
	saveState(dir, state)

	fmt.Printf("✅ 规格已产出: %s（输入 %d tok / 输出 %d tok / %.1fs）\n", specPath, result.PromptTokens, result.CompletionTokens, result.Seconds)
	if w := truncateWarning(result, "规格", cfg.MaxTokens); w != "" {
		fmt.Println(w)
	}
	fmt.Println("\n下一步：")
	fmt.Println("  1. 人工审查该规格（这是你的批权点——审查矛盾、不可实现、不可证伪的条款）")
	fmt.Println("  2. 通过 → devflow approve")
	fmt.Println("  3. 有问题 → 把意见写入 01-设计/审查意见.md，再运行 devflow design 修订")
	return nil
}

func cmdApprove(dir string, note string) error {
	state, err := loadState(dir)
	if err != nil {
		return err
	}
	latest := latestSpec(state)
	if latest == "" {
		return fmt.Errorf("尚无规格，先运行 devflow design")
	}
	fmt.Printf("待批准规格: %s\n（请先完整阅读全文再决定——批准后即冻结，研发只接收此文档）\n\n", latest)

	if note == "" {
		fmt.Print("是否批准冻结为基线？[y=批准 / n=退回] > ")
		reader := bufio.NewReader(os.Stdin)
		ans, _ := reader.ReadString('\n')
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ans)), "y") {
			fmt.Println("已选择退回。请把审查意见写入 01-设计/审查意见.md，然后运行 devflow design 修订。")
			return nil
		}
	}

	content := mustRead(filepath.Join(dir, latest))
	frozen := "01-设计/规格-冻结基线.md"
	full := content + fmt.Sprintf("\n\n---\n\n## 人工批准批注（%s）\n\n%s\n（本文件为冻结基线：研发/验证只接收本文档，修改须经人工批准。）\n", time.Now().Format("2006-01-02 15:04"), noteIfEmpty(note))
	if err := osWriteFile(filepath.Join(dir, frozen), []byte(full), 0o644); err != nil {
		return err
	}
	state.FrozenBaseline = frozen
	state.Stage = "approved"
	saveState(dir, state)
	fmt.Printf("✅ 基线已冻结: %s\n下一步：devflow build（研发循环，全自动，失败会结构化回传修复）\n", frozen)
	return nil
}

func noteIfEmpty(note string) string {
	if strings.TrimSpace(note) == "" {
		return "（无附加批注）"
	}
	return note
}

var versionRe = regexp.MustCompile(`规格-v(\d+)\.md$`)

// projectPromptAppendix V1.8：按项目配置拼装注入段——ddl_spec（建表规范原文）+ prompt_extra
func projectPromptAppendix(cfg Config, dir string) string {
	var b strings.Builder
	// V1.9.2R4：框架档注入设计侧——用户实锤：designSystem 无框架信息，冻结规格缺【项目结构】节，
	// impl 的"规格之外一律不加"与分层铁律冲突，Flash 档倒向规格侧产出平铺
	if cfg.Framework == "goframe" || cfg.Framework == "goframe-vite" {
		front := "Vite+Vue3 npm 工程（web/ 目录，流水线确定性构建）"
		if cfg.Framework == "goframe" {
			front = "后端内嵌静态页面"
		}
		b.WriteString("\n\n--------------------\n\n【框架落地约束（" + cfg.Framework + "，实现将严格按此结构交付）】\n\n" +
			"规格必须包含【项目结构】一节，按 GoFrame v2 标准分层描述：api/（Req/Res DTO+校验标签）、internal/controller/（薄控制器）、internal/service/（业务接口）、internal/logic/（业务实现，只调 dao）、internal/dao/（全部 SQL 访问）、internal/middleware/（响应信封中间件）、main.go（纯装配），前端为" + front + "。" +
			"此外基础设施行为必须进规格契约：①写操作（创建/取消/审批/导出等）的幂等键要求（参数名、缺失时的错误码）②限流策略（维度、阈值、超限错误码）③统一响应信封 {code, data, msg} 与错误码表。未写明的这些默认行为会被实现方自由发挥，必须钉死。")
	}
	if cfg.DDLSpec != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, cfg.DDLSpec)); err == nil && strings.TrimSpace(string(raw)) != "" {
			b.WriteString("\n\n--------------------\n\n【建表规范（存储设计必须逐条遵守）】\n\n" + string(raw))
			b.WriteString("\n\n存储设计硬要求：验收操典必须含【存储设计】一节：①表清单与用途 ②每表完整 CREATE TABLE SQL（对齐上方建表规范：InnoDB/utf8mb4/中文注释/无外键/主键自增/created_at+updated_at）③字段与接口字段的映射说明 ④唯一键/索引如何支撑并发冲突判定。该节批准后一并冻结，研发与审查都以它为验收依据。")
		} else {
			fmt.Printf("⚠️ ddl_spec 指向的文件不存在或为空：%s（忽略，按无存储设计继续）\n", cfg.DDLSpec)
		}
	}
	if strings.TrimSpace(cfg.PromptExtra) != "" {
		b.WriteString("\n\n--------------------\n\n【项目级额外约束（devflow.json prompt_extra，最高优先级）】\n\n" + cfg.PromptExtra)
	}
	return b.String()
}

// latestSpec 返回最新规格的相对路径
func latestSpec(s *State) string {
	if len(s.SpecVersions) == 0 {
		return ""
	}
	return s.SpecVersions[len(s.SpecVersions)-1]
}

func mustRead(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}
