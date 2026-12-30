package main

// main.go —— devflow CLI 入口
//
// 多 Agent 拓扑（按上下文边界拆，不按岗位拆——依据见 README）：
//   设计 Agent   （独立会话：需求→规格）
//   → 你（人工批准门：审查/退回/冻结）
//   → 研发 Agent （单循环：实现+测试拆调用，同一角色传递代码上下文）
//   → 确定性验证层（非模型：gofmt/build/vet/test -race，机械错误自愈）
//   → 独立审查 Agent（零共享上下文：对照规格核验）
//   → 弄坏变红（变异测试，证明测试不是摆设）

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// buildStamp —— 发版自证（R36 起）：ldflags -X 注入，启动日志+页面顶栏可查
// 用户不再需要猜"手里是哪版"——启动日志与页面顶栏直接显示版次
var buildStamp = "dev-" + "（源码构建）"

func main() {
	// V1.9.2R2 修复：version 不需要目录参数，必须在入口校验前放行
	// （用户实锤：devflow version 被参数校验拦截误打 usage，exe 已是新版却像旧的）
	// V1.9.2R23：serve 工作台不需要目录参数，同样前置放行
	if len(os.Args) >= 2 && os.Args[1] == "serve" {
		root := ""
		if len(os.Args) >= 3 {
			root = os.Args[2]
		}
		if err := cmdServe(root); err != nil {
			fmt.Fprintf(os.Stderr, "❌ serve: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "version" {
		fmt.Println("devflow v1.9.2 (2026-12-28)——含 Web 工作台 serve/环境体检一键安装/BYOK/R22 管道修复")
		return
	}
	if len(os.Args) < 3 {
		usage()
		os.Exit(1)
	}
	cmd, dir := os.Args[1], os.Args[2]
	var err error
	switch cmd {
	case "init":
		err = cmdInit(dir)
	case "design":
		err = cmdDesign(dir)
	case "approve":
		note := ""
		if len(os.Args) >= 5 && os.Args[3] == "-m" {
			note = os.Args[4]
		}
		err = cmdApprove(dir, note)
	case "build":
		err = cmdBuild(dir)
	case "audit":
		err = cmdAudit(dir)
	case "mutate":
		err = cmdMutate(dir)
	case "report":
		err = cmdReport(dir)
	case "version":
		fmt.Println("devflow v1.9.2 (2026-12-28)——含 Web 工作台 serve/环境体检一键安装/BYOK/R22 管道修复")
		err = nil
	case "reset":
		err = cmdReset(dir)
	case "doctor":
		err = cmdDoctor(dir)
	case "check":
		mutateCount := 0
		if len(os.Args) >= 5 && os.Args[3] == "--mutate" {
			fmt.Sscanf(os.Args[4], "%d", &mutateCount)
		}
		err = cmdCheck(dir, mutateCount)
	default:
		usage()
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Print(`devflow —— 多 Agent 研发流水线（多模型 · OpenAI 兼容端点）

用法:
  devflow init <项目目录>      初始化项目骨架（需求模板+验收操典+配置）
  devflow design <项目目录>    设计 Agent：需求→规格（v1；有审查意见时自动修订 vN）
  devflow approve <项目目录>   人工批准门：审查规格 → 冻结基线 [-m "批注"]
  devflow build <项目目录>     研发循环：实现→验证→根因回传→测试→验证（全自动）
  devflow audit <项目目录>     独立审查 Agent：零共享上下文对照规格核验
  devflow mutate <项目目录>    弄坏变红：变异测试，抓"永远绿"的无效测试
  devflow report <项目目录>    汇总流水线报告（token 账+轮次+判定）
  devflow check <任意Go项目>   对本地存量项目跑全量回归：build/vet/test -race
                               [--mutate N] 追加变异探测（不需要 init/key）
  devflow version              版本号（覆盖 exe 后先跑这个确认生效）
  devflow doctor <项目目录>    跑前自检：框架档/MySQL/node/npm/gcc/建表规范（❌ 清零再 design）
  devflow reset <项目目录>     重置：归档旧产物保留输入，回到可重新 design 的干净起点

环境变量:
  DEEPSEEK_API_KEY    DeepSeek key；或用 LLM_API_KEY（通用变量名，换提供商时用）
  DEEPSEEK_BASE_URL   可选（默认 AMD 平台 https://developer.amd.com.cn/radeon/api/v1）

推荐顺序:
  init → (写需求) → design → (人工审查) → design(修订)… → approve → build → audit → mutate → report
`)
}

func cmdInit(dir string) error {
	if _, err := os.Stat(dir); err == nil {
		if _, err2 := os.Stat(filepath.Join(dir, "state.json")); err2 == nil {
			return fmt.Errorf("目录已是 devflow 项目（state.json 已存在）")
		}
	}
	for _, sub := range []string{"00-输入", "01-设计", "02-研发", "03-验证"} {
		if err := osMkdirAll(filepath.Join(dir, sub)); err != nil {
			return err
		}
	}
	// V1.9.2R3 防覆盖：init 永不覆盖用户输入（已存在即跳过）——
	// reset 后误跑 init 会把需求原话/配置冲回模板，此路必须堵死
	initFiles := []struct {
		path string
		data []byte
	}{
		{filepath.Join(dir, "00-输入", "需求原始描述.md"), []byte(requirementTemplate)},
		{filepath.Join(dir, "00-输入", "验收操典模板.md"), []byte(ritualTemplate)},
	}
	for _, f := range initFiles {
		if _, err := os.Stat(f.path); err == nil {
			fmt.Printf("   跳过已存在：%s（不覆盖用户输入）\n", f.path)
			continue
		}
		if err := osWriteFile(f.path, f.data, 0o644); err != nil {
			return err
		}
	}
	cfgPath := filepath.Join(dir, "devflow.json")
	if _, err := os.Stat(cfgPath); err == nil {
		fmt.Printf("   跳过已存在：%s（不覆盖用户配置）\n", cfgPath)
	} else if err := saveConfig(dir, defaultConfig()); err != nil {
		return err
	}
	if err := saveState(dir, &State{Stage: "init"}); err != nil {
		return err
	}
	fmt.Printf("✅ 项目骨架已创建: %s\n\n下一步：\n", dir)
	fmt.Println("  1. 把需求原话写入 00-输入/需求原始描述.md（不用整理格式，原话最好）")
	fmt.Println("  2. 配置 key：如果用 start 脚本/devflow.bat 启动的，已完成，直接进第 3 步；")
	fmt.Println("     手动配置：Linux/macOS 用 export LLM_API_KEY=你的key，Windows 用 set LLM_API_KEY=你的key")
	fmt.Println("  3. devflow design " + dir)
	return nil
}

func nowStr() string { return time.Now().Format("2006-01-02 15:04") }
