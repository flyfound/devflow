package main

// project_complete.go —— V1.9.1 项目完整性门槛（用户判语："到了研发这一步，我要看到的是一个完整的项目"）
// 测试绿 ≠ 交付：分层缺失/前端缺失/测试为零的残缺项目不许被当成"完成"

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// checkProjectCompleteness 按框架档校验 02-研发/ 是完整项目
// 返回 (是否完整, 缺口清单)
func checkProjectCompleteness(target string, cfg Config) (bool, []string) {
	var gaps []string
	gf := strings.HasPrefix(cfg.Framework, "goframe")

	// 通用：main.go 与至少一个测试文件
	if _, err := os.Stat(filepath.Join(target, "main.go")); err != nil {
		gaps = append(gaps, "缺 main.go（项目入口）")
	}
	hasTest := false
	_ = filepath.WalkDir(target, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, "_test.go") && !strings.Contains(filepath.ToSlash(path), "node_modules/") {
			hasTest = true
		}
		return nil
	})
	if !hasTest {
		gaps = append(gaps, "缺测试文件（无 _test.go）")
	}

	// R9：DDL 执行权归人工——操典含存储节时 schema.sql 是硬产物（表结构+种子数据，人工执行）
	if cfg.DDLSpec != "" {
		raw := mustRead(filepath.Join(target, "schema.sql"))
		if strings.TrimSpace(raw) == "" {
			gaps = append(gaps, "缺 schema.sql（操典含存储设计节：表结构与种子数据必须产出 SQL 文件交人工执行，禁止代码自动建表）")
		} else {
			up := strings.ToUpper(raw)
			if !strings.Contains(up, "CREATE TABLE") {
				gaps = append(gaps, "schema.sql 中未发现 CREATE TABLE（表结构与操典存储节不符）")
			}
			// R13：历史基础数据也是硬产物（用户 2026-12-27 明确要求）
			if !strings.Contains(up, "INSERT INTO") {
				gaps = append(gaps, "schema.sql 缺 INSERT INTO（历史基础数据：管理员账号/基础分类/商品/会员/历史订单样例）")
			}
		}
	}

	// R13：goframe-vite 档 README 是硬产物——前端工程化启动命令必须可查（用户 2026-12-27 明确要求）
	if gf && strings.Contains(cfg.Framework, "vite") {
		rd := mustRead(filepath.Join(target, "README.md"))
		low := strings.ToLower(rd)
		if strings.TrimSpace(rd) == "" {
			gaps = append(gaps, "缺 README.md（须含后端 go run . 与前端 npm run dev/build 启动命令）")
		} else if !strings.Contains(low, "npm run") {
			gaps = append(gaps, "README.md 缺前端工程化启动命令（cd web && npm install && npm run dev）")
		}
	}

	if gf {
		// goframe 系：分层目录必须存在
		for _, layer := range []string{"internal", "internal/dao", "internal/logic"} {
			if fi, err := os.Stat(filepath.Join(target, layer)); err != nil || !fi.IsDir() {
				gaps = append(gaps, fmt.Sprintf("缺分层目录 %s（goframe 档分层铁律）", layer))
			}
		}
		// dao 层禁止写死连接
		_ = filepath.WalkDir(filepath.Join(target, "internal"), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			raw := mustRead(path)
			if strings.Contains(raw, "root:root@") || strings.Contains(raw, "devflow:devflow123@tcp") {
				gaps = append(gaps, fmt.Sprintf("%s 疑似硬编码数据库连接（必须走 config.yaml）", filepath.ToSlash(path)))
			}
			return nil
		})
	}
	return len(gaps) == 0, gaps
}
