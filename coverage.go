package main

// coverage.go —— A 标准覆盖度确定性门槛（V1.6，2026-12-22 实测教训编码）
// 教训：测试通过 ≠ 覆盖了规格全部验收标准——漏掉的 A 标准不会自己报警。
// A 编号清单从冻结规格确定性提取，与测试文件里的 // A<编号> 注释对照，
// 缺口直接写进根因回传——零模型成本。

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var specARe = regexp.MustCompile(`\*\*A(\d+)\*\*`)
var testARe = regexp.MustCompile(`//\s*A(\d+)\b`)

// specANumbers 从冻结规格提取 A 编号清单（去重、按数值排序）
func specANumbers(spec string) []string {
	seen := map[int]bool{}
	for _, m := range specARe.FindAllStringSubmatch(spec, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		seen[n] = true
	}
	return formatANums(seen)
}

func formatANums(seen map[int]bool) []string {
	ns := make([]int, 0, len(seen))
	for n := range seen {
		ns = append(ns, n)
	}
	sort.Ints(ns)
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		out = append(out, "A"+strconv.Itoa(n))
	}
	return out
}

// testACoverage 扫描 dir 下所有 _test.go 的 // A<编号> 标注，返回 specA 清单中缺失的项
func testACoverage(dir string, specA []string) []string {
	found := map[int]bool{}
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		for _, m := range testARe.FindAllStringSubmatch(string(b), -1) {
			n, aerr := strconv.Atoi(m[1])
			if aerr == nil {
				found[n] = true
			}
		}
		return nil
	})
	var missing []string
	for _, a := range specA {
		n, _ := strconv.Atoi(strings.TrimPrefix(a, "A"))
		if !found[n] {
			missing = append(missing, a)
		}
	}
	return missing
}
