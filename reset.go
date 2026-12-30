package main

// reset.go —— V1.9.1 重置项目：归档旧流水线产物，回到"可重新 design"的干净起点
// 保留：00-输入/（需求原话）、devflow.json、建表规范、验收操典模板
// 归档（不删除，可追溯）：01-设计/、02-研发/、03-验证/、报告.md、state.json

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// resetKeepPaths 重置时保留在原位的内容
var resetKeepPaths = map[string]bool{
	"00-输入": true, "devflow.json": true,
	"建表规范.txt": true, "建表规范.md": true, "验收操典模板.md": true,
}

func cmdReset(dir string) error {
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("项目目录不存在：%s", dir)
	}
	statePath := filepath.Join(dir, "state.json")
	designDir := filepath.Join(dir, "01-设计")
	if _, err := os.Stat(statePath); err != nil {
		if _, derr := os.Stat(designDir); derr != nil {
			// V1.9.2R3b：干净但缺 state 的场景要补建而不是报错——
			// 用户实锤：此前 reset 归档了旧 state，再 reset 时撞防呆分支，重建永远不执行
			if err := saveState(dir, &State{Stage: "init"}); err != nil {
				return err
			}
			fmt.Printf("✅ 已补建初始 state.json（%s）——项目本就干净，无需归档\n", dir)
			fmt.Printf("\n下一步（先验枪再烧 token）：\n  1. devflow doctor %s\n  2. devflow design %s\n", dir, dir)
			return nil
		}
	}

	stamp := time.Now().Format("20060102-150405")
	archiveDir := filepath.Join(dir, "archive", "重置-"+stamp)
	if err := osMkdirAll(archiveDir); err != nil {
		return err
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	moved := 0
	for _, e := range entries {
		name := e.Name()
		if resetKeepPaths[name] || name == "archive" {
			continue
		}
		if err := os.Rename(filepath.Join(dir, name), filepath.Join(archiveDir, name)); err != nil {
			return fmt.Errorf("归档 %s 失败: %w", name, err)
		}
		moved++
	}

	// V1.9.2R3 根修：重建初始 state——design 的入口要求 state.json 存在，
	// reset 归档旧 state 后必须补发新的，否则用户必然撞上"先执行 devflow init"（而 init 会覆盖输入！）
	if err := saveState(dir, &State{Stage: "init"}); err != nil {
		return err
	}

	fmt.Printf("✅ 已重置：%s\n", dir)
	fmt.Printf("   旧产物归档：%s（%d 项，可追溯不删除）\n", filepath.ToSlash(filepath.Join("archive", "重置-"+stamp)), moved)
	fmt.Println("   保留：00-输入/需求原话、devflow.json、建表规范")
	fmt.Println("   已重建初始 state.json——直接 design，不需要 init（init 会覆盖需求原话，别跑）")
	fmt.Println("\n下一步（先验枪再烧 token）：")
	fmt.Printf("  1. devflow doctor %s   ← 框架档/MySQL/node 必须 ✅\n", dir)
	fmt.Printf("  2. devflow design %s\n", dir)
	return nil
}
