package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// R5：修复轮上下文瘦身——b2c-admin 实锤：testFix 轮"规格+全部实现+全部测试"三合一全量塞，
// 30+ 接口项目上下文爆炸 → 模型输出散文/截断 → 提取失败 → 下轮更肥 → 连续炸到耗尽。
// 原则：行为修复按需附材料（失败测试 + 其 import 的项目内实现），结构重组才附全量实现。

// failFileRe 从 go test 输出解析失败/编译报错所在的测试文件
var failFileRe = regexp.MustCompile(`([A-Za-z0-9_\-\\/]+_test\.go):\d+`)

// importRe 抓 import 字符串（单行与块内均适用）
var importRe = regexp.MustCompile(`"(?U:[A-Za-z0-9_\-./]+)"`)

// slimTestMaterials 生成 testFix 轮的瘦身材料：
// 失败测试文件全文 + 这些文件 import 的项目内实现包的全部 .go + 测试输出尾部。
// 种子测试文件解析不出时，退化为全部上一版测试文件。
// 总量超 maxChars 时从小到大丢弃关联实现（保测试文件），并返回实际附上的文件数。
func slimTestMaterials(target, out string, maxChars int) (string, int) {
	seeds := map[string]bool{}
	for _, m := range failFileRe.FindAllStringSubmatch(out, -1) {
		rel := filepath.ToSlash(filepath.Clean(strings.ReplaceAll(strings.ReplaceAll(m[1], "\\", "/"), "/", "/")))
		// 兼容输出里带 target 前缀的情况
		if _, err := os.Stat(filepath.Join(target, rel)); err != nil {
			for _, p := range allRelFiles(target, "_test.go") {
				if strings.HasSuffix(p, rel) {
					rel = p
					break
				}
			}
		}
		if _, err := os.Stat(filepath.Join(target, rel)); err == nil {
			seeds[rel] = true
		}
	}
	if len(seeds) == 0 {
		for _, p := range allRelFiles(target, "_test.go") {
			seeds[p] = true
		}
	}

	module := goModulePath(target)
	deps := map[string]bool{} // 被种子测试 import 的项目内实现文件
	for rel := range seeds {
		raw := mustRead(filepath.Join(target, rel))
		for _, im := range importRe.FindAllStringSubmatch(extractImportBlock(raw), -1) {
			path := im[1]
			if module == "" || !strings.HasPrefix(path, module+"/") {
				continue
			}
			sub := strings.TrimPrefix(path, module+"/")
			if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(sub))); err != nil {
				continue
			}
			for _, p := range allRelFiles(filepath.Join(target, filepath.FromSlash(sub)), ".go") {
				relp, _ := filepath.Rel(target, p)
				if !strings.HasSuffix(relp, "_test.go") {
					deps[filepath.ToSlash(relp)] = true
				}
			}
		}
	}

	var b strings.Builder
	used := 0
	emit := func(rel string, must bool) bool {
		raw := mustRead(filepath.Join(target, filepath.FromSlash(rel)))
		if !must && b.Len()+len(raw) > maxChars {
			return false
		}
		b.WriteString("=== FILE: " + rel + " ===\n```go\n" + raw + "\n```\n\n")
		used++
		return true
	}
	// 测试文件必附；实现按预算从大到小丢弃（大文件最可能超出贡献）
	testRels := sortedKeys(seeds)
	for _, rel := range testRels {
		emit(rel, true)
	}
	depRels := sortedKeysDeps(deps, target)
	for _, rel := range depRels {
		if !emit(rel, false) {
			break
		}
	}
	b.WriteString("【测试输出（尾部）】\n```\n" + tailLines(out, 120) + "\n```\n")
	return b.String(), used
}

// implOnlyMaterials 结构重组材料：spec + 全部实现（不塞测试）——重组任务需要看全实现，
// 但 testFix 的测试全文只会挤爆上下文。返回字符串由调用方拼。
func implOnlyMaterials(target string) string {
	return snapshotCodeNoTests(target)
}

// snapshotCodeNoTests 全部非测试 .go 文件（结构重组/审查用）
func snapshotCodeNoTests(target string) string {
	var b strings.Builder
	_ = filepath.WalkDir(target, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(target, path)
		b.WriteString("=== FILE: " + filepath.ToSlash(rel) + " ===\n```go\n" + mustRead(path) + "\n```\n\n")
		return nil
	})
	return b.String()
}

func allRelFiles(root, suffix string) []string {
	var out []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, suffix) {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(out)
	return out
}

func extractImportBlock(src string) string {
	i := strings.Index(src, "import (")
	if i >= 0 {
		if j := strings.Index(src[i:], ")"); j > 0 {
			return src[i : i+j]
		}
	}
	if i = strings.Index(src, "import \""); i >= 0 {
		if j := strings.Index(src[i:], "\n"); j > 0 {
			return src[i : i+j]
		}
	}
	return ""
}

func goModulePath(target string) string {
	raw := mustRead(filepath.Join(target, "go.mod"))
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	return ""
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// sortedKeysDeps 关联实现按大小升序排列（小文件优先保留，预算超了丢大文件）
func sortedKeysDeps(m map[string]bool, target string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sizes := map[string]int64{}
	for _, k := range out {
		if fi, err := os.Stat(filepath.Join(target, filepath.FromSlash(k))); err == nil {
			sizes[k] = fi.Size()
		}
	}
	sort.Slice(out, func(i, j int) bool { return sizes[out[i]] < sizes[out[j]] })
	return out
}
