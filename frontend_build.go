package main

// frontend_build.go —— V1.8.1 goframe-vite 档：确定性前端构建（npm install + npm run build）
// 网络源固定 npmmirror（国内可达）；超时保护；输出截尾防刷屏

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const npmRegistry = "https://registry.npmmirror.com"
const frontendBuildTimeout = 10 * time.Minute
const npmOutputTail = 60

// buildFrontend 在 target/web 下执行 npm install + npm run build
// 返回 (是否成功, 失败时的输出尾部)
func buildFrontend(target string) (bool, string) {
	webDir := filepath.Join(target, "web")
	if _, err := os.Stat(filepath.Join(webDir, "package.json")); err != nil {
		return false, "缺少 web/package.json（前端工程未产出，无法 npm 构建）"
	}
	if err := runNpm(webDir, "install", "--registry="+npmRegistry, "--no-audit", "--no-fund", "--loglevel=error"); err != nil {
		return false, "npm install 失败：\n" + tailLines(err.Error(), npmOutputTail)
	}
	if err := runNpm(webDir, "run", "build"); err != nil {
		return false, "npm run build 失败：\n" + tailLines(err.Error(), npmOutputTail)
	}
	dist := filepath.Join(webDir, "dist")
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		return false, "构建后未产出 web/dist/index.html（检查 vite.config.js 的 outDir）"
	}
	return true, ""
}

// runNpm 执行 npm 命令：npx_windows 兼容（npm.cmd），失败返回输出尾部
func runNpm(dir string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), frontendBuildTimeout)
	defer cancel()
	name := "npm"
	if runtimeWindows() {
		name = "npm.cmd"
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		msg := err.Error()
		if ctx.Err() == context.DeadlineExceeded {
			msg = "前端构建超时（>10 分钟）"
		}
		return fmt.Errorf("%s\n--- npm 输出尾部 ---\n%s", msg, buf.String())
	}
	return nil
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// runtimeWindows 平台判断（devflow 本身跨平台编译，npm 可执行名不同）
func runtimeWindows() bool {
	return os.PathSeparator == '\\'
}
