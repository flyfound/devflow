package main

// mutate.go —— 弄坏变红（变异测试）：证明测试不是摆设
// 方法：翻转源码中的比较运算符 → 跑 go test → 期望变红（变异被"击杀"）
// 变异存活 = 该处行为没有测试看住 = 测试有效性警报

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type mutation struct {
	File string // 相对路径
	Line int    // 1-based
	From string
	To   string
}

var (
	eqRe  = strings.NewReplacer("==", "!=")
	neqRe = strings.NewReplacer("!=", "==")
)

// collectMutations 收集非测试 .go 文件中的可变异行（跳过注释/导入/结构体 tag）
func collectMutations(target string) []mutation {
	var out []mutation
	_ = filepath.WalkDir(target, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(target, path)
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		for i, line := range strings.Split(string(b), "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "//") || strings.HasPrefix(t, "import") || t == "" {
				continue
			}
			// 跳过 struct tag 行与 URL 常量
			if strings.Contains(t, "json:\"") || strings.Contains(t, "http://") || strings.Contains(t, "https://") {
				continue
			}
			if strings.Contains(t, "==") || strings.Contains(t, "!=") {
				op := "=="
				if strings.Contains(t, "!=") {
					op = "!="
				}
				out = append(out, mutation{File: filepath.ToSlash(rel), Line: i + 1, From: op})
			}
		}
		return nil
	})
	return out
}

func applyMutation(content string, op string) string {
	if op == "==" {
		return eqRe.Replace(content)
	}
	return neqRe.Replace(content)
}

// RunMutations 执行变异试验；每个试验后还原文件
func RunMutations(target string, count int, verbose bool) (total, killed int, detail string) {
	goPath, err := goBin()
	if err != nil {
		return 0, 0, "找不到 go 命令: " + err.Error()
	}
	muts := collectMutations(target)
	if len(muts) == 0 {
		return 0, 0, "未找到可变异的比较运算符（源码中没有 == 或 != ）"
	}
	rnd := rand.New(rand.NewSource(time.Now().UnixNano()))
	rnd.Shuffle(len(muts), func(i, j int) { muts[i], muts[j] = muts[j], muts[i] })
	if count > len(muts) {
		count = len(muts)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# 弄坏变红记录（变异测试）\n\n**目的**：证明测试不是摆设——行为被破坏时测试必须变红。变异存活 = 该处行为没有测试看住。\n\n| # | 位置 | 变异 | 结果 |\n|---|---|---|---|\n")

	for i := 0; i < count; i++ {
		m := muts[i]
		file := filepath.Join(target, filepath.FromSlash(m.File))
		orig, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		lines := strings.Split(string(orig), "\n")
		origLine := lines[m.Line-1]
		var mutatedLine string
		if m.From == "==" {
			mutatedLine = strings.Replace(origLine, "==", "!=", 1)
		} else {
			mutatedLine = strings.Replace(origLine, "!=", "==", 1)
		}
		lines[m.Line-1] = mutatedLine
		if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			continue
		}

		out, code, _ := runCmd(target, 180*time.Second, goPath, "test", "-count=1", "./...")
		// 还原（无论如何）
		_ = os.WriteFile(file, orig, 0o644)

		total++
		var verdict string
		switch {
		case code != 0 && (strings.Contains(out, "build failed") || strings.Contains(out, "syntax error")):
			verdict = "➖ 变异导致编译失败（不计入统计）"
			total-- // 不计入
		case code == 0:
			verdict = "⚠️ **存活——该行为无测试看住**"
		default:
			verdict = "✅ 击杀（测试变红）"
			killed++
		}
		fmt.Fprintf(&b, "| %d | %s:%d | `%s` → `%s` | %s |\n", i+1, m.File, m.Line, m.From, opposite(m.From), verdict)
		if verbose {
			fmt.Printf("  变异 %d/%d %s:%d %s→%s : %s\n", i+1, count, m.File, m.Line, m.From, opposite(m.From), verdict)
		}
	}
	fmt.Fprintf(&b, "\n**结果：共 %d 个有效变异，击杀 %d，存活 %d。**\n\n> 判读：存活 > 0 时应补充对应行为的测试；编译失败型变异不计入统计。\n", total, killed, total-killed)
	return total, killed, b.String()
}

func opposite(op string) string {
	if op == "==" {
		return "!="
	}
	return "=="
}

func cmdMutate(dir string) error {
	state, err := loadState(dir)
	if err != nil {
		return err
	}
	if !state.Build.Green {
		return fmt.Errorf("弄坏变红前置条件：研发循环已全绿（先 devflow build）")
	}
	cfg := loadConfig(dir)
	if !cfg.StageOn("mutate") {
		fmt.Println("⏭️ 已按 devflow.json pipeline.mutate=false 跳过弄坏变红（人工选择）")
		return nil
	}
	target := filepath.Join(dir, devDir)
	fmt.Printf("▶ 弄坏变红（%d 个变异试验）...\n", cfg.MutateCount)
	total, killed, detail := RunMutations(target, cfg.MutateCount, true)
	state.Mutate = MutateStats{Total: total, Killed: killed, Survived: total - killed}
	saveState(dir, state)
	path := filepath.Join(dir, "03-验证", "弄坏变红-记录.md")
	if err := osWriteFile(path, []byte(detail), 0o644); err != nil {
		return err
	}
	fmt.Printf("✅ 记录已存: %s（击杀 %d / %d）\n", path, killed, total)
	return nil
}
