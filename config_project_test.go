package main

// config_project_test.go —— config.yaml 生成器单测（不连任何数据库，只测内容与幂等）
import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteProjectConfigFull(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Framework: "goframe"}
	cfg.Mysql = MysqlConf{Host: "127.0.0.1", Port: 3306, User: "root", Password: "pw1", Database: "ai"}
	cfg.Redis = RedisConf{Host: "127.0.0.1", Port: 6379, Password: "pw2", DB: 10}
	writeProjectConfig(dir, cfg)
	b, err := os.ReadFile(filepath.Join(dir, "manifest", "config", "config.yaml"))
	if err != nil {
		t.Fatalf("config.yaml 未生成: %v", err)
	}
	s := string(b)
	for _, want := range []string{
		`mysql:root:pw1@tcp(127.0.0.1:3306)/ai`,
		`charset: "utf8mb4"`,
		`address: "127.0.0.1:6379"`,
		`password: "pw2"`,
		`db: 10`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("config.yaml 缺少 %q:\n%s", want, s)
		}
	}
}

func TestWriteProjectConfigSkipWhenEmpty(t *testing.T) {
	dir := t.TempDir()
	writeProjectConfig(dir, Config{}) // 全空 → 不生成
	if _, err := os.Stat(filepath.Join(dir, "manifest", "config", "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("未配置时应不生成 config.yaml")
	}
}

func TestFrameworkSystemsDataRule(t *testing.T) {
	cfg := Config{Framework: "goframe"}
	impl, _, _ := frameworkSystems(cfg)
	if strings.Contains(impl, "数据访问约束") {
		t.Fatalf("未配 mysql/redis 不应追加数据访问规则")
	}
	cfg.Mysql.Host = "127.0.0.1"
	impl, _, _ = frameworkSystems(cfg)
	if !strings.Contains(impl, "数据访问约束") || !strings.Contains(impl, "contrib/drivers/mysql") {
		t.Fatalf("配置 mysql 后应追加数据访问规则")
	}
	impl2, _, _ := frameworkSystems(Config{Framework: "goframe"})
	if strings.Contains(impl2, "数据访问约束") {
		t.Fatalf("stdlib/goframe 判断互不影响——空配置不应追加")
	}
}

func TestWriteProjectConfigStdlibNoFile(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{} // 默认 stdlib；即便配了 mysql 也不生成
	cfg.Mysql = MysqlConf{Host: "127.0.0.1", Port: 3306, User: "root", Password: "pw1", Database: "ai"}
	writeProjectConfig(dir, cfg)
	if _, err := os.Stat(filepath.Join(dir, "manifest", "config", "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("stdlib 模式不应生成 config.yaml")
	}
}
