package main

// util.go —— 小工具函数

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	return -1
}

// drainHumanNotes —— r29：读取并清空人工指令箱（工作台聊天通道写入的 人工指令.md）。
// 消费型：读后即删，防同一指令重复注入多轮。空/不存在返回 ""。
func drainHumanNotes(dir string) string {
	p := filepath.Join(dir, "人工指令.md")
	b, err := os.ReadFile(p)
	if err != nil || len(strings.TrimSpace(string(b))) == 0 {
		return ""
	}
	_ = os.Remove(p)
	return strings.TrimSpace(string(b))
}

// appendHumanNotes —— 修复轮材料统一追加人工指令（最高优先级约束）
func appendHumanNotes(dir string, user string) string {
	if h := drainHumanNotes(dir); h != "" {
		fmt.Printf("  💬 已注入人工指令（%d 字，来自工作台聊天通道）\n", len([]rune(h)))
		return user + "\n\n【人工最新指令（工作台聊天通道，最高优先级约束，覆盖既有约定时以本指令为准）】\n" + h
	}
	return user
}
