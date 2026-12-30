package main

// config_project.go —— 把 devflow.json 里的 mysql/redis 连接信息落成 GoFrame 标准 config.yaml
// 设计原则（2026-12-23 与用户约定）：连接信息只在 devflow.json 一处可调，改完重跑 build 即生效；
// 生成的项目代码一律 g.Cfg/g.DB()/g.Redis() 读配置，禁止硬编码账号密码。
import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// writeProjectConfig 每次提取实现文件后重写 config.yaml（工具生成，模型禁输出该文件）
func writeProjectConfig(dir string, cfg Config) {
	if !strings.HasPrefix(cfg.Framework, "goframe") {
		return // stdlib 模式不生成 config.yaml（代码不用 gf，写了也是死文件）
	}
	if cfg.Mysql.Host == "" && cfg.Redis.Host == "" {
		return
	}
	content := "# 由 devflow 自动生成——改连接信息请编辑项目 devflow.json 的 mysql/redis 段后重跑 build\n"
	if cfg.Mysql.Host != "" {
		link := fmt.Sprintf("mysql:%s:%s@tcp(%s:%d)/%s",
			cfg.Mysql.User, cfg.Mysql.Password, cfg.Mysql.Host, cfg.Mysql.Port, cfg.Mysql.Database)
		content += fmt.Sprintf(`database:
  default:
    link: "%s"
    charset: "utf8mb4"
`, link)
	}
	if cfg.Redis.Host != "" {
		content += fmt.Sprintf(`redis:
  default:
    address: "%s:%d"
    password: "%s"
    db: %d
`, cfg.Redis.Host, cfg.Redis.Port, cfg.Redis.Password, cfg.Redis.DB)
	}
	// R11：落点对齐 GoFrame 惯例与操典 6.1（manifest/config/config.yaml）——
	// 根目录版与 manifest 版并存会导致配置漂移（gf 搜索顺序决定读哪份）
	cfgDir := filepath.Join(dir, "manifest", "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		fmt.Printf("  ⚠️ config.yaml 写入失败: %v\n", err)
		return
	}
	// 旧版根目录 config.yaml 清理（升级项目）
	_ = os.Remove(filepath.Join(dir, "config.yaml"))
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte(content), 0o644); err != nil {
		fmt.Printf("  ⚠️ config.yaml 写入失败: %v\n", err)
	}
}
