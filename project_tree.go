package main

// project_tree.go —— V1.9.2 收敛时打印产物目录树摘要：平铺/分层一眼可见
// （b2c-admin 二次教训：模型在 goframe 档下产出平铺，用户看目录才发现——产物形态必须现场明示）

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

func printProjectTree(target string) {
	fmt.Println("\n📁 02-研发 产物结构：")
	entries := map[string]int{} // 相对目录 → go 文件数
	_ = filepath.WalkDir(target, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, ".vue") &&
			!strings.HasSuffix(path, ".html") && filepath.Base(path) != "package.json" {
			return nil
		}
		rel, _ := filepath.Rel(target, path)
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir == "." {
			dir = "(根目录)"
		}
		entries[dir]++
		return nil
	})
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("   %-28s %d 个文件\n", k+"/", entries[k])
	}
	flat, layered := entries["(根目录)"], 0
	for k, v := range entries {
		if strings.HasPrefix(k, "internal/") {
			layered += v
		}
		_ = v
	}
	if layered == 0 && flat > 0 {
		fmt.Println("   ⚠️ 全部平铺在根目录——若你配置了 goframe 系档位，这说明该目录的 devflow.json 未生效")
	}
}
