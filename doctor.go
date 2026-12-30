package main

// doctor.go —— V1.9.1 跑前自检：配置生效状态 + 环境连通性，一眼看到"这套配置会走哪条路"
// 背景 2026-12-24：b2c-admin 首跑实际走了 stdlib 档（framework 未生效），残缺项目被当交付物——
// 配置类问题必须在 design 之前暴露，而不是烧完 token 才发现

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func cmdDoctor(dir string) error {
	cfg := loadConfig(dir)

	fmt.Println("▶ devflow 跑前自检")
	fmt.Printf("  框架档：%-14s", cfg.Framework)
	switch {
	case cfg.Framework == "goframe":
		fmt.Println("→ GoFrame 分层（api/controller/service/logic/dao/model），前端为 CDN 版静态页")
	case cfg.Framework == "goframe-vite":
		fmt.Println("→ GoFrame 分层 + Vite/Vue3 npm 工程（流水线确定性构建）")
	case cfg.Framework == "stdlib":
		fmt.Println("→ 标准库单包平铺（无分层、无前端层）⚠️ 如需架构设计请配 goframe / goframe-vite")
	default:
		fmt.Printf("→ 未知档位 %q ⚠️（有效值：stdlib / goframe / goframe-vite）\n", cfg.Framework)
	}

	fmt.Printf("  模型：%-14s 审查：%s\n", cfg.Model, orDash(cfg.AuditModel))
	fmt.Printf("  轮次：实现≤%d 测试≤%d  race=%v  变异=%d\n", cfg.MaxImplRounds, cfg.MaxTestRounds, cfg.Race, cfg.MutateCount)

	// pipeline 开关
	fmt.Printf("  流程开关：audit=%v mutate=%v\n", cfg.StageOn("audit"), cfg.StageOn("mutate"))

	// ddl_spec
	if cfg.DDLSpec != "" {
		if _, err := os.Stat(filepath.Join(dir, cfg.DDLSpec)); err == nil {
			fmt.Printf("  建表规范：%s ✅ 存在（design 将产存储设计节）\n", cfg.DDLSpec)
		} else {
			fmt.Printf("  建表规范：%s ❌ 文件不存在——建表 SQL 将无规范约束\n", cfg.DDLSpec)
		}
	} else {
		fmt.Println("  建表规范：未配置 ddl_spec ⚠️（连库场景强烈建议配置）")
	}

	// prompt_extra
	if cfg.PromptExtra != "" {
		fmt.Printf("  额外约束：prompt_extra 已配置（%d 字，注入 design/impl/test 三段）\n", len([]rune(cfg.PromptExtra)))
	} else {
		fmt.Println("  额外约束：prompt_extra 未配置（可选）")
	}

	// mysql 连通性（TCP 拨号——devflow 保持零第三方依赖，账号密码正确性由实现首跑验证）
	if cfg.Mysql.Host != "" {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(cfg.Mysql.Host, fmt.Sprint(cfg.Mysql.Port)), 3*time.Second)
		if err != nil {
			fmt.Printf("  MySQL：%s:%d ❌ 连不上（%v）——检查服务是否启动\n", cfg.Mysql.Host, cfg.Mysql.Port, err)
		} else {
			conn.Close()
			fmt.Printf("  MySQL：%s:%d ✅ 端口可达（库 %s 将由实现自动创建）\n", cfg.Mysql.Host, cfg.Mysql.Port, cfg.Mysql.Database)
		}
	} else {
		fmt.Println("  MySQL：未配置（项目将无持久化）")
	}

	// goframe-vite 档：node/npm
	if cfg.Framework == "goframe-vite" {
		for _, tool := range []string{"node", "npm"} {
			if p, err := exec.LookPath(tool); err == nil {
				out, _ := exec.Command(p, "--version").CombinedOutput()
				fmt.Printf("  %s：✅ %s（%s）\n", tool, firstLine(string(out)), p)
			} else {
				fmt.Printf("  %s：❌ 不在 PATH——goframe-vite 档无法 npm 构建\n", tool)
			}
		}
	}

	// race：gcc
	if cfg.Race {
		if _, err := exec.LookPath("gcc"); err == nil {
			fmt.Println("  gcc：✅ 存在（-race 可用）")
		} else {
			fmt.Println("  gcc：❌ 不在 PATH——-race 会降级为普通测试（装 WinLibs 后需把 bin 加入 PATH）")
		}
	}

	// go 版本
	if p, err := exec.LookPath("go"); err == nil {
		out, _ := exec.Command(p, "version").CombinedOutput()
		fmt.Printf("  go：%s\n", firstLine(string(out)))
	} else {
		fmt.Println("  go：❌ 不在 PATH")
	}

	// 冻结基线状态
	state, err := loadState(dir)
	if err == nil {
		if state.FrozenBaseline != "" {
			fmt.Printf("  项目状态：%s（基线已冻结：%s）\n", state.Stage, state.FrozenBaseline)
		} else {
			fmt.Printf("  项目状态：%s（尚未冻结基线）\n", state.Stage)
		}
	}

	fmt.Println("\n结论：以上任意 ❌/⚠️ 先解决再跑 design——配置问题烧 token 才暴露就晚了")
	return nil
}

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' || r == '\r' {
			return s[:i]
		}
	}
	return trimSpaceStr(s)
}

func trimSpaceStr(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

var _ = net.JoinHostPort
