package main

// check.go —— 对本地存量项目跑确定性验证（不涉及 AI、不需要 init）
// 这是"支持读取本地项目代码"的第一步：全量回归 + 变异探测直接作用于你的仓库

import (
	"fmt"
	"os"
	"path/filepath"
)

// cmdCheck 对任意 Go 模块目录执行：build/vet → 全量测试(-race -cover) → 可选变异探测
// 用法：devflow check <项目目录> [--mutate N]
func cmdCheck(dir string, mutateCount int) error {
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return fmt.Errorf("%s 不是 Go 模块（缺 go.mod）——check 面向本地存量项目；PHP 项目验证器暂未支持", dir)
	}

	fmt.Printf("▶ 确定性验证（build/vet/test 全量，目标：%s）\n", dir)

	bv := RunBuildVet(dir)
	if !bv.Passed {
		fmt.Printf("\n❌ build/vet 未通过：\n%s\n", bv.Output)
		return fmt.Errorf("构建未通过（见上方输出）")
	}
	fmt.Println("✅ build + vet 通过")

	ts := RunTests(dir, true)
	verdict := "❌"
	if ts.Passed {
		verdict = "✅"
	}
	fmt.Printf("%s go test（race=%v, coverage=%s）\n", verdict, ts.RaceUsed, ts.Coverage)
	if !ts.Passed {
		fmt.Printf("\n失败详情：\n%s\n", ts.Output)
		return fmt.Errorf("测试未通过——以上失败的测试就是你这次改动影响到的行为守卫")
	}

	if mutateCount > 0 {
		fmt.Printf("▶ 弄坏变红（%d 个变异试验）...\n", mutateCount)
		total, killed, detail := RunMutations(dir, mutateCount, true)
		fmt.Printf("   击杀 %d / %d（存活 %d —— 存活即无守卫区域）\n", killed, total, total-killed)
		if err := osWriteFile(filepath.Join(dir, "devflow-check-变异记录.md"), []byte(detail), 0o644); err != nil {
			return err
		}
	}

	fmt.Println("\n结果：全量回归通过——现有测试守卫下的行为未被破坏。")
	fmt.Println("注意：守卫效力 = 断言覆盖面；覆盖盲区用 --mutate 探测或看 coverage 报告。")
	return nil
}
