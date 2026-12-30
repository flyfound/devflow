package main

// extract.go —— 从模型输出提取 === FILE: 路径 === 代码块
// 盲测教训：输出可能被 token 上限截断，闭合围栏缺失时取到文件末尾（EOF 容忍）
// 实现注意：Go regexp（RE2）不支持前瞻断言，改为手动切片解析

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// 标记行：=== FILE: 路径 === 后跟 ``` 围栏行
var markerRe = regexp.MustCompile(`(?m)^=== FILE: (.+?) ===[ \t]*\n` + "```" + `[a-zA-Z0-9]*[ \t]*\n`)

type ExtractedFile struct {
	Path    string
	Content string
}

// normalizeMarkers R10：标记强制换行——模型输出流可能丢失换行把两个标记挤在同一行
// （2026-12-26 实锤：mkdir "...product.go=== FILE: internal" 非法目录名 → build 中断），
// 每个标记前强制补 \n，让 (?m)^ 锚点永远命中
func normalizeMarkers(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "=== FILE:", "\n=== FILE:")
	text = strings.ReplaceAll(text, "=== DELETE:", "\n=== DELETE:")
	return text
}

// winBadChars Windows 文件名非法字符（提取出的路径一旦含它们必然写盘失败）
const winBadChars = `\/:*?"<>|`

// sanitizeRelPath 消洗提取出的相对路径：截断混入的标记串、校验非法字符。
// 返回 (干净路径, 是否可用)
func sanitizeRelPath(rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if i := strings.Index(rel, "==="); i >= 0 {
		rel = strings.TrimSpace(rel[:i]) // 同行标记混入：取前段
	}
	if rel == "" {
		return "", false
	}
	for _, ch := range winBadChars {
		if ch == '/' || ch == '\\' { // 路径分隔符合法（Windows 反斜杠由 ToSlash/Clean 规范）
			continue
		}
		if strings.ContainsRune(rel, ch) {
			return "", false
		}
	}
	if strings.ContainsAny(rel, "\x00") {
		return "", false
	}
	return rel, true
}

// closeRe R14：真闭合围栏——``` 行之后（允许空行）必须紧跟下一个 FILE/DELETE 标记
// 或文本末尾。修复：README.md 含 markdown 代码块（```bash 及嵌套 ```）被
// strings.Index("\n```") 误闭合，后续 .go 文件内容拼接破坏 → 成片语法错误
// （2026-12-27 实锤：order.go 112 行起 unexpected keyword go，自愈/修复轮均原样——
// 文件本身已写坏，重写多少轮都白搭）
// fenceRe：行首围栏行（``` 可带语言后缀）。闭合判定取 seg 内**最后一个**命中——
// markdown 文件（README 实锤）内容里的 ```bash/嵌套 ``` 都在前，提取器自身闭合必然
// 是 seg 内最后一个行首 ```；模型输出末尾的说明文字（e2e 实锤）在闭合之后，自然被丢弃
var fenceRe = regexp.MustCompile(`(?m)^` + "```" + `[a-zA-Z0-9]*[ \t]*\r?$`)

// isRealMarker R14：标记真伪验证——真标记必须紧跟闭合围栏（允许空行）或位于文本开头。
// README 的 markdown 内容里可能嵌套 "=== FILE: x ===\n```go" 示例（伪标记），
// 不验证会被 markerRe 命中 → 幽灵文件覆盖真实文件
func isRealMarker(text string, pos int) bool {
	head := strings.TrimRight(text[:pos], " \t\r\n")
	if head == "" {
		return true // 文本开头（normalizeMarkers 会给首个标记前补 \n）
	}
	if strings.HasSuffix(head, "```") {
		return true // 上一文件闭合围栏
	}
	// R10 挤行残尾：前文最后一行是缺 === 结尾的标记残行，后面是拆行出的真标记
	lines := strings.Split(head, "\n")
	last := lines[len(lines)-1]
	if strings.HasPrefix(last, "=== FILE:") && !strings.HasSuffix(last, "===") {
		return true
	}
	return false // 代码围栏内的伪标记（markdown 示例，README 实锤）
}

// ExtractFiles 提取全部文件块；拒绝越界路径
func ExtractFiles(text, targetDir string) ([]ExtractedFile, error) {
	text = normalizeMarkers(text)
	matches := markerRe.FindAllStringSubmatchIndex(text, -1)
	// R14：过滤伪标记（markdown 内容嵌套示例）——seg 边界同样只对真标记
	real := make([][]int, 0, len(matches))
	for _, m := range matches {
		if isRealMarker(text, m[0]) {
			real = append(real, m)
		}
	}
	matches = real
	if len(matches) == 0 {
		return nil, fmt.Errorf("输出中未找到任何 === FILE: 路径 === 代码块")
	}
	var out []ExtractedFile
	for i, m := range matches {
		rel := strings.TrimSpace(text[m[2]:m[3]])
		if c, ok := sanitizeRelPath(rel); ok {
			rel = c
		} else {
			fmt.Printf("  ⚠️ 跳过非法路径: %q\n", rel)
			continue
		}
		clean := filepath.Clean(rel)
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			fmt.Printf("  ⚠️ 跳过越界路径: %s\n", rel)
			continue
		}
		start := m[1] // 围栏行结束处
		end := len(text)
		segEnd := end
		if i+1 < len(matches) {
			segEnd = matches[i+1][0]
		}
		seg := text[start:segEnd]
		// R14：闭合围栏 = seg 内最后一个行首 ```（markdown 嵌套/尾注文字双兼容）
		if locs := fenceRe.FindAllStringIndex(seg, -1); len(locs) > 0 {
			end = start + locs[len(locs)-1][0]
		} else if i+1 >= len(matches) {
			fmt.Printf("  ⚠️ 最后一个文件块未找到闭合围栏（疑似输出截断，按 EOF 容忍提取）: %s\n", clean)
		}
		content := strings.TrimRight(text[start:end], " \t\r\n") + "\n"
		out = append(out, ExtractedFile{Path: clean, Content: content})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("代码块全部越界或为空")
	}
	return out, nil
}

// WriteExtracted 把提取的文件写入 targetDir
// pipelineManagedFiles 流水线托管文件：模型输出一律忽略（V1.8.1 实测教训——
// 测试轮重写 go.mod 抹掉 tidy 的 indirect 条目，go test 报 updates needed 打地鼠）
var pipelineManagedFiles = map[string]bool{
	"go.mod": true, "go.sum": true, "config.yaml": true,
}

func WriteExtracted(files []ExtractedFile, targetDir string) error {
	for _, f := range files {
		// R11：按 basename 匹配托管文件——模型输出 manifest/config/config.yaml 这类
		// 子目录变体同样拦截（曾因全路径匹配漏拦，两份 config.yaml 并存配置漂移）
		base := strings.ToLower(filepath.Base(filepath.ToSlash(f.Path)))
		if base == "go.mod" {
			if _, statErr := os.Stat(filepath.Join(targetDir, "go.mod")); statErr == nil {
				fmt.Printf("  ⏭️ go.mod 已存在，跳过模型覆盖（间接依赖由 tidy 维护）\n")
				continue
			}
		} else if pipelineManagedFiles[base] {
			fmt.Printf("  ⏭️ 跳过流水线托管文件（依赖/连接由 tidy 与 devflow.json 维护）: %s\n", f.Path)
			continue
		}
		abs := filepath.Join(targetDir, f.Path)
		if err := osMkdirAll(filepath.Dir(abs)); err != nil {
			fmt.Printf("  ⚠️ 写盘跳过（目录创建失败 %v）: %s\n", err, f.Path)
			continue // R10：单文件失败不毁整批响应
		}
		if err := osWriteFile(abs, []byte(f.Content), 0o644); err != nil {
			fmt.Printf("  ⚠️ 写盘跳过（写入失败 %v）: %s\n", err, f.Path)
			continue
		}
		fmt.Printf("  写出: %s (%d chars)\n", f.Path, len(f.Content))
	}
	return nil
}

// ===== R7：DELETE 协议 =====
// 重组需要删除旧文件而修复机制此前只有写能力（b2c-admin 实锤：新拆分文件与旧
// middleware.go 并存 → Idempotency/Recover/Trace 三组 redeclared）。
// 模型输出单独标记行 === DELETE: 相对路径 ===，流水线机械执行。

var deleteMarkerRe = regexp.MustCompile(`(?m)^=== DELETE: (.+?) ===[ \t]*\r?\n`)

// deletableExt 允许删除的源码扩展名；托管文件与项目元数据一律拒绝
var deletableExt = map[string]bool{
	".go": true, ".vue": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
	".css": true, ".scss": true, ".html": true, ".json": true, ".md": true,
}

var deleteForbidden = map[string]bool{
	"go.mod": true, "go.sum": true, "config.yaml": true, "state.json": true,
	"devflow.json": true, "schema.sql": true,
}

// deleteForbiddenFiles 精确文件名禁删（大小写不敏感比对）——main.go 是入口，
// 删掉后完整性门槛要烧一轮才发现，前置拦截
var deleteForbiddenFiles = map[string]bool{
	"main.go": true, "go.mod": true, "go.sum": true,
	"config.yaml": true, "state.json": true, "devflow.json": true, "schema.sql": true,
}

// ExtractDeletes 提取 DELETE 标记并做安全过滤，返回可安全删除的相对路径
func ExtractDeletes(text, targetDir string) []string {
	text = normalizeMarkers(text)
	var out []string
	for _, m := range deleteMarkerRe.FindAllStringSubmatch(text, -1) {
		rel := strings.TrimSpace(m[1])
		if c, ok := sanitizeRelPath(rel); ok {
			rel = c
		} else {
			continue
		}
		clean := filepath.Clean(filepath.ToSlash(rel))
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) || clean == "." {
			fmt.Printf("  ⚠️ DELETE 跳过越界路径: %s\n", rel)
			continue
		}
		if deleteForbidden[strings.ToLower(clean)] || deleteForbiddenFiles[strings.ToLower(clean)] {
			fmt.Printf("  ⚠️ DELETE 拒绝托管/入口文件: %s\n", rel)
			continue
		}
		if !deletableExt[strings.ToLower(filepath.Ext(clean))] {
			fmt.Printf("  ⚠️ DELETE 拒绝非源码文件: %s\n", rel)
			continue
		}
		if _, err := os.Stat(filepath.Join(targetDir, filepath.FromSlash(clean))); err != nil {
			continue // 文件本就不存在，静默跳过
		}
		out = append(out, clean)
	}
	return out
}

// ApplyDeletes 机械执行删除，返回删除数
func ApplyDeletes(targetDir string, rels []string) int {
	n := 0
	for _, rel := range rels {
		if err := os.Remove(filepath.Join(targetDir, filepath.FromSlash(rel))); err == nil {
			fmt.Printf("  🗑️ 已删除旧文件: %s\n", rel)
			n++
		}
	}
	return n
}

// ApplyDeletesGuarded R8：带删空包守卫的删除——被删文件所在目录若在本响应无替代文件落点
// 且删除后变空包（无 .go），必导致 import 方编译失败（b2c-admin 实锤：middleware 删空 →
// handlers.go is not in std）→ 拒绝该删除，止血而非事后烧轮次
func ApplyDeletesGuarded(targetDir string, rels []string, files []ExtractedFile) int {
	destDirs := map[string]bool{}
	for _, f := range files {
		destDirs[strings.ToLower(filepath.ToSlash(filepath.Dir(f.Path)))] = true
	}
	n := 0
	for _, rel := range rels {
		abs := filepath.Join(targetDir, filepath.FromSlash(rel))
		dir := filepath.ToSlash(filepath.Dir(rel))
		if !destDirs[strings.ToLower(dir)] {
			rem := remainingGoFiles(targetDir, dir, rel)
			if rem == 0 {
				fmt.Printf("  ⛔ 拒绝删空包: %s（本响应无 %s/ 的替代文件，删除后包将变空，import 方必炸）\n", rel, dir)
				continue
			}
		}
		if err := os.Remove(abs); err == nil {
			fmt.Printf("  🗑️ 已删除旧文件: %s\n", rel)
			n++
		}
	}
	return n
}

// remainingGoFiles 删除 rel 后，其目录还剩几个 .go 文件（不含 rel 自身）
func remainingGoFiles(targetDir, dir, rel string) int {
	n := 0
	root := filepath.Join(targetDir, filepath.FromSlash(dir))
	if dir == "." {
		root = targetDir
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		r, _ := filepath.Rel(targetDir, path)
		if filepath.ToSlash(r) != rel {
			n++
		}
		return nil
	})
	return n
}
