package main

// R19 回归：缺包分类——引用错误（父包叶子）与真缺包分置处置

import (
	"os"
	"path/filepath"
	"testing"
)

func TestR19_ClassifyRefErrorVsTrueMissing(t *testing.T) {
	dir := t.TempDir()
	// dao 是单包叶子（package dao）
	daoDir := filepath.Join(dir, "internal/dao")
	os.MkdirAll(daoDir, 0o755)
	os.WriteFile(filepath.Join(daoDir, "dao.go"), []byte("package dao\n\nvar D = 1\n"), 0o644)
	// controller 是容器包（只有子目录，无直接 .go）
	os.MkdirAll(filepath.Join(dir, "internal/controller"), 0o755)

	refErrs, trueMissing := classifyMissingPackages(dir, []string{
		"internal/dao/account",      // 父包 dao 是叶子 → 引用错误
		"internal/controller/oplog", // 父包 controller 是容器 → 真缺包
		"main.go/sub",               // 父是文件不存在 → 真缺包兜底
	})
	if len(refErrs) != 1 || refErrs[0] != "internal/dao/account" {
		t.Fatalf("dao/account 应判引用错误: refErrs=%v", refErrs)
	}
	if len(trueMissing) != 2 {
		t.Fatalf("oplog 与 main.go/sub 应判真缺包: trueMissing=%v", trueMissing)
	}
}

func TestR19_IsLeafPackage(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "logic")
	os.MkdirAll(p, 0o755)
	os.WriteFile(filepath.Join(p, "x.go"), []byte("// 注释\n\npackage logic\n"), 0o644)
	if !isLeafPackage(p) {
		t.Fatal("package logic 目录应判叶子包")
	}
	// 目录名与 package 名不一致（internal 等容器）
	os.WriteFile(filepath.Join(dir, "internal_y.go"), []byte("package main\n"), 0o644)
}
