package main

// verify.go —— 确定性验证层（不依赖模型）
// 盲测教训：机械错误（未用 import、未格式化）先自动修复再考虑喂模型，省 token 和轮次

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func osMkdirAll(p string) error { return os.MkdirAll(p, 0o755) }
func osWriteFile(p string, b []byte, m os.FileMode) error {
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	return os.WriteFile(p, b, m)
}

// goBin 返回 go 命令；找不到时报错
func goBin() (string, error) {
	for _, c := range []string{"go", "/usr/local/go/bin/go"} {
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("找不到 go 命令——请确认已安装 Go 并在 PATH 中")
}

func runCmd(dir string, timeout time.Duration, name string, args ...string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	// V1.8：goframe 项目给子进程注入 GF_GCFG_PATH——go test 的 CWD 是包目录，
	// g.Cfg() 找不到项目根的 config.yaml 会静默失败（建库建表自举踩坑点）
	if goFrameSniff(dir) {
		env := os.Environ()
		env = append(env, "GF_GCFG_PATH="+dir)
		cmd.Env = env
	}
	var buf strings.Builder
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	code := 0
	if err != nil {
		code = exitCode(err)
	}
	return buf.String(), code, err
}

// VerifyResult 确定性验证结果
type VerifyResult struct {
	GoFmtFixed  bool   // gofmt 有实际修复
	ImportFixed bool   // 自动移除过未使用 import
	Output      string // 最后一次验证的合并输出
	Passed      bool
	Coverage    string
	RaceUsed    bool
}

var importErrRe = regexp.MustCompile(`(?m)^\s*(\S+?\.go):(\d+):\d+: "([^"]+)" imported and not used`)
var coverageRe = regexp.MustCompile(`coverage: ([\d.]+)% of statements`)
var raceRe = regexp.MustCompile(`(?i)-race requires|cgo|C compiler`)

// goFrameSniff 项目是否依赖 GoFrame（go.mod 含 gogf/gf）——V1.7 框架模式自动适配
func goFrameSniff(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	return err == nil && strings.Contains(string(b), "gogf/gf")
}

// ensureGoEnv 框架模式必须能拉第三方模块：未显式配置 GOPROXY 时用国内源（2026-12-23 实测可达）
func ensureGoEnv() {
	if os.Getenv("GOPROXY") == "" {
		_ = os.Setenv("GOPROXY", "https://goproxy.cn,direct")
	}
}

// RunBuildVet 构建+静态检查，机械错误先自愈重试一轮；GoFrame 项目自动 tidy 拉依赖
func RunBuildVet(dir string) VerifyResult {
	res := VerifyResult{}
	goPath, err := goBin()
	if err != nil {
		res.Output = err.Error()
		return res
	}
	gf := goFrameSniff(dir)
	if gf {
		ensureGoEnv()
		if _, statErr := os.Stat(filepath.Join(dir, "go.sum")); statErr != nil {
			fmt.Printf("  📦 检测到 GoFrame 项目，go mod tidy 拉取依赖...\n")
			runCmd(dir, 180*time.Second, goPath, "mod", "tidy")
		}
	}
	out := runBuildVetOnce(dir, goPath, &res)
	if !res.Passed && gf && strings.Contains(out, "missing go.sum entry") {
		fmt.Printf("  📦 新增依赖导致 go.sum 缺项，重新 tidy...\n")
		runCmd(dir, 180*time.Second, goPath, "mod", "tidy")
		out = runBuildVetOnce(dir, goPath, &res)
	}
	// V1.9.1：修复轮代码 import 变化后 go.mod 失配（updates to go.mod needed）——
	// b2c-admin 同款风险：tidy 只在 go.sum 缺失时跑，修复轮改 import 就死循环
	if !res.Passed && gf && strings.Contains(out, "updates to go.mod needed") {
		fmt.Printf("  📦 修复轮改动了 import，重新 tidy 同步 go.mod...\n")
		runCmd(dir, 180*time.Second, goPath, "mod", "tidy")
		out = runBuildVetOnce(dir, goPath, &res)
	}
	// R6：module 前缀自愈——模型重组时"改了全部 import 前缀却忘改 go.mod"（b2c-admin 实锤：
	// is not in std = import 前缀与 go.mod module 名不匹配），机械改写对齐，不烧模型
	if !res.Passed && strings.Contains(out, "is not in std") {
		if n := autoFixModulePrefix(dir, out); n > 0 {
			fmt.Printf("  🔧 module 前缀自愈：%d 个文件 import 已对齐 go.mod\n", n)
			out = runBuildVetOnce(dir, goPath, &res)
		}
	}
	if res.Passed {
		return res
	}
	fixed, _ := AutoFixMechanical(dir, out)
	res.GoFmtFixed = res.GoFmtFixed || fixed
	out2 := runBuildVetOnce(dir, goPath, &res)
	if res.Passed {
		return res
	}
	res.Output = out + "\n---- 自愈重试后 ----\n" + out2
	return res
}

func runBuildVetOnce(dir, goPath string, res *VerifyResult) string {
	var all strings.Builder
	out, code, _ := runCmd(dir, 120*time.Second, goPath, "build", "./...")
	all.WriteString(out)
	if code != 0 {
		res.Output = all.String()
		return all.String()
	}
	out, code, _ = runCmd(dir, 120*time.Second, goPath, "vet", "./...")
	all.WriteString(out)
	res.Passed = code == 0
	res.Output = all.String()
	return all.String()
}

// RunTests go test（-race -cover，race 环境缺失时降级）
func RunTests(dir string, withRace bool) VerifyResult {
	if goFrameSniff(dir) {
		ensureGoEnv()
	}
	res := VerifyResult{}
	goPath, err := goBin()
	if err != nil {
		res.Output = err.Error()
		return res
	}
	args := []string{"test", "-cover", "-count=1", "./..."}
	if withRace {
		args = []string{"test", "-race", "-cover", "-count=1", "./..."}
		res.RaceUsed = true
	}
	out, code, _ := runCmd(dir, 300*time.Second, goPath, args...)
	if code != 0 && withRace && raceRe.MatchString(out) && !strings.Contains(out, "--- FAIL") {
		fmt.Println("  ⚠️ -race 环境缺失（无 cgo/gcc），降级为普通测试")
		res.RaceUsed = false
		out, code, _ = runCmd(dir, 300*time.Second, goPath, "test", "-cover", "-count=1", "./...")
	}
	if m := coverageRe.FindStringSubmatch(out); m != nil {
		res.Coverage = m[1] + "%"
	}
	res.Passed = code == 0
	res.Output = out
	return res
}

// undefinedSymRe 抓 undefined: 符号报错——R22 升级：带包前缀全名（model.DashboardTTL），
// 旧正则在点号截断只抓到包名，清单指令变废话
var undefinedSymRe = regexp.MustCompile(`undefined: ((?:[A-Za-z0-9_]+)(?:\.[A-Za-z0-9_]+)*)`)

// extractMissingSymbols R16：从构建报错提取"被引用但未定义"的符号清单。
// b2c-admin 实锤：controller 子包引用 respondErr/bindJSON 等 10 个辅助函数全部
// undefined（落点没钉死+半套输出）——缺包清单抓不到包内符号缺失，符号清单补位
func extractMissingSymbols(buildOutput string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range undefinedSymRe.FindAllStringSubmatch(buildOutput, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// redeclaredRe R22：同包同名符号重复声明（修复轮重输出后旧文件未删）
var redeclaredRe = regexp.MustCompile(`([A-Za-z0-9_\\/.\-]+\.go):\d+:\d+: ([A-Za-z0-9_]+) redeclared in this block`)

// detectRedeclared R22：从报错提取"重复声明的文件→符号"对（新文件 vs other declaration 的旧文件）
func detectRedeclared(buildOutput string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range redeclaredRe.FindAllStringSubmatch(buildOutput, -1) {
		key := m[1] + "|" + m[2]
		if !seen[key] {
			seen[key] = true
			out = append(out, filepath.ToSlash(m[1])+" 的 "+m[2])
		}
	}
	return out
}

// seamRe R20：接缝错位特征——文件中段出现 import（截断续写接错内容）
var seamRe = regexp.MustCompile(`([A-Za-z0-9_\\/.\-]+\.go):\d+:\d+: imports must appear before other declarations`)

// detectSeamCorruption R20：从构建报错提取"接缝错位"文件清单
// （b2c-admin 实锤：interfaces.go/oplog.go 中段出现 import 块 = 续写段接错内容）
func detectSeamCorruption(buildOutput string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range seamRe.FindAllStringSubmatch(buildOutput, -1) {
		f := filepath.ToSlash(m[1])
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// isLeafPackage R19：目录是否已是叶子包——有直接 .go 文件且 package 名与目录名一致
// （b2c-admin 实锤：dao 是单包，auth.go 引用 internal/dao/account → is not in std；
// R13 清单指令"补齐文件"误导模型创建错误子包——应改 import）
func isLeafPackage(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	base := strings.ToLower(filepath.Base(dir))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "package ") {
				return strings.EqualFold(strings.TrimPrefix(line, "package "), base)
			}
			if line != "" && !strings.HasPrefix(line, "//") {
				break
			}
		}
	}
	return false
}

// classifyMissingPackages R19：把 is not in std 的缺失包分为两类
// 引用错误 = 父目录已是叶子包（该建包的层级已实现，引用方 import 写错）
// 真缺包   = 父目录不是叶子包（结构树里应有但未产出，需补完整文件）
func classifyMissingPackages(target string, pkgs []string) (refErrors, trueMissing []string) {
	for _, rel := range pkgs {
		parent := filepath.Dir(rel)
		if parent == "." || parent == "" {
			trueMissing = append(trueMissing, rel)
			continue
		}
		if isLeafPackage(filepath.Join(target, parent)) {
			refErrors = append(refErrors, rel)
		} else {
			trueMissing = append(trueMissing, rel)
		}
	}
	return
}

// extractMissingPackages R13：从构建报错确定性提取"本项目缺失的包"清单。
// 2026-12-27 实锤：impl 输出半套（cmd.go 引用 internal/logic/oplog、authmw 引用
// internal/response，但这两个包的文件根本没输出）→ 修复轮模型没有"缺什么"的
// 显式清单，轮次耗尽也没补齐。机械提取附进修复材料，消除模糊归因
func extractMissingPackages(buildOutput, module string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range notInStdRe.FindAllStringSubmatch(buildOutput, -1) {
		pkg := filepath.ToSlash(m[1])
		if module == "" || !strings.HasPrefix(pkg, module+"/") {
			continue
		}
		rel := strings.TrimPrefix(pkg, module+"/")
		if !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
		}
	}
	return out
}

// AutoFixMechanical 确定性自愈：移除未使用 import + gofmt。返回是否有实际修改
func AutoFixMechanical(dir string, buildOutput string) (bool, error) {
	changed := false
	for _, m := range importErrRe.FindAllStringSubmatch(buildOutput, -1) {
		file := filepath.Join(dir, filepath.FromSlash(filepath.ToSlash(m[1])))
		pkg := m[3]
		if fixRemoveImport(file, pkg) {
			changed = true
			fmt.Printf("  🔧 自动移除未使用 import: %s <- %q\n", m[1], pkg)
		}
	}
	// R7：重组漏 import 自愈（b2c-admin 实锤：logic 层 11 处 undefined: time）——
	// 标准库标识符未导入是机械错误，映射表兜底；项目内包（store/consts 等）不在此列，交修复轮
	// R10 体检：报错路径可能是 backslash（Windows go build 输出），ToSlash 统一后再 FromSlash，
	// 否则跨平台跑 devflow 时 Join 产出含反斜杠的假路径 → 自愈静默失败
	for _, m := range undefinedRe.FindAllStringSubmatch(buildOutput, -1) {
		file := filepath.Join(dir, filepath.FromSlash(filepath.ToSlash(m[1])))
		if pkg, ok := stdlibPkgOf[m[2]]; ok {
			if fixAddImport(file, pkg) {
				changed = true
				fmt.Printf("  🔧 自动补标准库 import: %s <- %q\n", m[1], pkg)
			}
		}
	}
	goPath, gerr := goBin()
	if gerr != nil {
		return changed, gerr
	}
	out, code, _ := runCmd(dir, 60*time.Second, goPath, "fmt", "./...")
	if code != 0 {
		// 语法错误时 go fmt 无法完成——明确说明，不冒充"已格式化"
		fmt.Printf("  ⚠️ gofmt 无法完成（存在语法错误，交给修复环节处理）\n")
	} else if strings.TrimSpace(out) != "" {
		changed = true // go fmt 会打印它重写的文件名
		fmt.Printf("  🔧 gofmt 已格式化: %s", out)
	}
	return changed, nil
}

// fixRemoveImport 从文件的 import 块中移除指定包；返回是否修改
func fixRemoveImport(file, pkg string) bool {
	b, err := os.ReadFile(file)
	if err != nil {
		fmt.Printf("  ⚠️ import 自愈不可读 %s: %v\n", file, err)
		return false
	}
	lines := strings.Split(string(b), "\n")
	var out []string
	inBlock := false
	removed := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "import (") {
			inBlock = true
			out = append(out, line)
			continue
		}
		if inBlock && t == ")" {
			inBlock = false
			out = append(out, line)
			continue
		}
		if inBlock && strings.Contains(t, `"`+pkg+`"`) {
			removed = true
			continue
		}
		if !inBlock && strings.HasPrefix(t, "import ") && strings.Contains(t, `"`+pkg+`"`) {
			removed = true
			continue
		}
		out = append(out, line)
	}
	if !removed {
		return false
	}
	return os.WriteFile(file, []byte(strings.Join(out, "\n")), 0o644) == nil
}

// notInStdRe 提取 "package X is not in std" 中的 X
var notInStdRe = regexp.MustCompile(`package ([A-Za-z0-9_./-]+) is not in std`)

// autoFixModulePrefix 检测 import 前缀与 go.mod module 名不匹配并机械改写。
// 返回改写的文件数；无 go.mod / 前缀一致 / 无报错匹配时返回 0。
func autoFixModulePrefix(dir, out string) int {
	module := goModulePath(dir)
	if module == "" {
		return 0
	}
	wrong := map[string]bool{}
	for _, m := range notInStdRe.FindAllStringSubmatch(out, -1) {
		parts := strings.Split(m[1], "/")
		if parts[0] != module {
			wrong[parts[0]] = true
		}
	}
	if len(wrong) == 0 {
		return 0
	}
	n := 0
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		raw := mustRead(path)
		mod := raw
		for w := range wrong {
			mod = strings.ReplaceAll(mod, `"`+w+`/`, `"`+module+`/`)
			mod = strings.ReplaceAll(mod, `"`+w+`"`, `"`+module+`"`)
		}
		if mod != raw {
			if err := os.WriteFile(path, []byte(mod), 0o644); err == nil {
				n++
			}
		}
		return nil
	})
	return n
}

// ===== R7：标准库未导入自愈 =====

// undefinedRe 抓 "xxx.go:行:列: undefined: 标识符"（未导入包名、未定义标识符都报 undefined）
var undefinedRe = regexp.MustCompile(`([A-Za-z0-9_\\/\-.]+\.go):\d+:\d+: undefined: ([A-Za-z0-9_]+)`)

// stdlibPkgOf 标识符 → 标准库 import 路径（只收高频常用；项目内包绝不在此列）
var stdlibPkgOf = map[string]string{
	"time": "time", "fmt": "fmt", "errors": "errors", "strings": "strings",
	"sort": "sort", "sync": "sync", "context": "context", "os": "os", "io": "io",
	"bytes": "bytes", "strconv": "strconv", "regexp": "regexp", "math": "math",
	"json": "encoding/json", "http": "net/http", "url": "net/url",
	"atomic": "sync/atomic", "sql": "database/sql", "base64": "encoding/base64",
	"hex": "encoding/hex", "csv": "encoding/csv", "rand": "math/rand",
	"bigint": "math/big", "uuid": "crypto/rand", "md5": "crypto/md5",
	"sha256": "crypto/sha256", "x509": "crypto/x509", "pem": "encoding/pem",
	"template": "text/template", "filepath": "path/filepath", "path": "path",
	"bufio": "bufio", "flag": "flag", "log": "log", "runtime": "runtime",
	"unicode": "unicode", "utf8": "unicode/utf8",
	"httptest": "net/http/httptest", "quick": "testing/quick",
	"testing": "testing",
}

// fixAddImport 给文件 import 块补标准库；已有则不动。返回是否修改
func fixAddImport(file, pkg string) bool {
	b, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	raw := string(b)
	imp := `"` + pkg + `"`
	// 粗判已导入：import 块或单行 import 里出现该路径则跳过
	if strings.Contains(raw, imp) {
		return false
	}
	// 语法错误文件不碰（undefined 可能只是连锁反应）
	if i := strings.Index(raw, "import ("); i >= 0 {
		insertAt := i + len("import (\n")
		mod := raw[:insertAt] + "\t" + imp + "\n" + raw[insertAt:]
		return os.WriteFile(file, []byte(mod), 0o644) == nil
	}
	if i := strings.Index(raw, "import "); i >= 0 {
		// 单行 import：转块
		lineEnd := strings.Index(raw[i:], "\n")
		if lineEnd < 0 {
			return false
		}
		lineEnd += i
		mod := raw[:i] + "import (\n\t" + imp + "\n\n" + raw[i+7:lineEnd] + "\n)" + raw[lineEnd:]
		return os.WriteFile(file, []byte(mod), 0o644) == nil
	}
	// 无 import 块：package 行后插入（含文件开头就是 package 行的情况）
	if i := strings.Index(raw, "\npackage "); i >= 0 {
		if j := strings.Index(raw[i+1:], "\n"); j >= 0 {
			end := i + 1 + j + 1
			mod := raw[:end] + "\nimport (\n\t" + imp + "\n)\n" + raw[end:]
			return os.WriteFile(file, []byte(mod), 0o644) == nil
		}
	}
	if strings.HasPrefix(raw, "package ") {
		if j := strings.Index(raw, "\n"); j >= 0 {
			end := j + 1
			mod := raw[:end] + "\nimport (\n\t" + imp + "\n)\n" + raw[end:]
			return os.WriteFile(file, []byte(mod), 0o644) == nil
		}
	}
	return false
}
