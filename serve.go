package main

// serve.go —— devflow 本地 Web 工作台（V1.9.2R23 新增）
//
// 定位：浏览器壳 + 编排层。r22 管道代码一行不碰——
// 阶段执行 = 起子进程调 devflow 自身 CLI（stdout 逐行读 → SSE 广播），
// 人工指令 = 复用管道现成输入口（01-设计/审查意见.md、approve -m）。
// 安全约定：API key 仅存本进程内存，绝不落盘、绝不打日志；子进程通过环境变量接收。

import (
	"archive/zip"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nwaples/rardecode/v2"
)

//go:embed web
var webFS embed.FS

// ---- 全局工作台状态 ----

var (
	serveMu      sync.Mutex // 阶段执行互斥：同一时刻只跑一个子进程
	runningStage string     // 当前运行中的阶段（空=空闲）
	runningProj  string     // 当前运行中的项目
	cancelRun    context.CancelFunc
	logMu        sync.Mutex
	logRing      []string // 最近 500 行日志（断线重连回放）
	logSubs      map[chan string]bool
	logSubMu     sync.Mutex
	byokMu       sync.Mutex
	byokBase     string // BYOK 接口地址（内存）
	byokKey      string // BYOK API key（内存，不落盘）
	byokModel    string
)

// ---- SSE 日志广播 ----

// broadcast —— 日志/事件广播到所有 SSE 订阅者（非阻塞：订阅者慢不拖垮主流程）
func broadcast(line string) {
	logMu.Lock()
	logRing = append(logRing, line)
	if len(logRing) > 500 {
		logRing = logRing[len(logRing)-500:]
	}
	logMu.Unlock()
	logSubMu.Lock()
	for ch := range logSubs {
		select {
		case ch <- line:
		default:
		}
	}
	logSubMu.Unlock()
}

// pushLog —— 打日志：stdout + 内存 ring（500 行回放）+ SSE 广播三合一
func pushLog(format string, args ...any) {
	line := time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, args...)
	fmt.Println(line)
	broadcast(line)
}

// ---- 入口 ----

// cmdServe —— serve 命令入口：启动 HTTP 工作台（浏览器替代 cmd 的操作面）
func cmdServe(root string) error {
	if root == "" {
		root = "."
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(abs, "serve", "projects"), 0o755); err != nil {
		return err
	}
	logSubs = map[chan string]bool{}
	addr := "127.0.0.1:8080"
	if p := os.Getenv("DEVFLOW_SERVE_ADDR"); p != "" {
		addr = p
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", handleIndex)
	mux.HandleFunc("POST /api/upload", handleUpload)
	mux.HandleFunc("GET /api/projects", handleProjects)
	mux.HandleFunc("POST /api/run", handleRun)
	mux.HandleFunc("POST /api/stop", handleStop)
	mux.HandleFunc("GET /api/events", handleEvents)
	mux.HandleFunc("GET /api/state", handleState)
	mux.HandleFunc("GET /api/env", handleEnv)
	mux.HandleFunc("POST /api/env/install", handleEnvInstall)
	mux.HandleFunc("POST /api/config", handleConfig)
	mux.HandleFunc("GET /api/config", handleConfigGet)
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
		serveJSON(w, map[string]string{"version": buildStamp})
	})
	mux.HandleFunc("GET /api/models", handleModels)
	mux.HandleFunc("GET /api/profiles", handleProfiles)
	mux.HandleFunc("POST /api/profiles/save", handleProfilesSave)
	mux.HandleFunc("POST /api/profiles/activate", handleProfilesActivate)
	mux.HandleFunc("POST /api/profiles/delete", handleProfilesDelete)
	mux.HandleFunc("POST /api/import", handleImport)
	mux.HandleFunc("POST /api/chat", handleChat)
	mux.HandleFunc("GET /api/chat", handleChatGet)
	mux.HandleFunc("GET /api/artifact", handleArtifact)

	if pf := loadProfiles(); pf.Active != "" {
		if err := activateProfile(pf.Active); err == nil {
			pushLog("已自动激活配置档案「%s」", pf.Active)
		} else {
			pushLog("⚠ 配置档案「%s」激活失败：%v（工作台页面重新保存 key 即可）", pf.Active, err)
		}
	}
	pushLog("工作台启动：%s（数据根 %s）· 版次 %s", addr, abs, buildStamp)
	srv := &http.Server{Addr: addr, Handler: mux}
	return srv.ListenAndServe()
}

// ---- 页面 ----

// handleIndex —— 首页：返回内嵌 web/index.html（单二进制交付，无外部文件依赖）
func handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	// r36b：禁 HTML 缓存——换 exe 后前端必须跟着新（浏览器缓存旧页 = "换了 exe 前端还是老样子"）
	w.Header().Set("Cache-Control", "no-store")
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.FileServer(http.FS(sub)).ServeHTTP(w, r)
}

// ---- 项目上传（zip 自动解压，md/图片存档） ----

// handleUpload —— 上传 zip/rar/md/截图 → 存 materials/ → zip/rar 自动解压为新项目
func handleUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 200<<20)
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		serveError(w, "上传过大或格式错误（上限 200MB）", 400)
		return
	}
	kind := r.FormValue("kind") // zip | md | image
	proj := strings.TrimSpace(r.FormValue("project"))
	if proj == "" || strings.ContainsAny(proj, "/\\") {
		serveError(w, "project 名非法", 400)
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		serveError(w, "缺少 file 字段", 400)
		return
	}
	defer file.Close()

	root := serveRoot()
	pdir := filepath.Join(root, proj)
	switch kind {
	case "archive":
		// r26：zip / rar 都支持（用户 WinRAR 右键产出 .rar）
		ext := strings.ToLower(filepath.Ext(hdr.Filename))
		if ext == ".rar" {
			if err := unrarInto(file, pdir); err != nil {
				serveError(w, "rar 解压失败："+err.Error(), 400)
				return
			}
		} else if ext == ".zip" {
			if err := unzipInto(file, pdir); err != nil {
				serveError(w, "zip 解压失败："+err.Error(), 400)
				return
			}
		} else {
			serveError(w, "项目归档只支持 .zip / .rar（当前 "+hdr.Filename+"）", 400)
			return
		}
		pushLog("项目 %s：%s 已上传并解压 → %s", proj, hdr.Filename, pdir)
	case "md":
		buf, _ := io.ReadAll(file)
		name := safeName(hdr.Filename, "doc.md")
		if err := os.WriteFile(filepath.Join(pdir, "materials", name), buf, 0o644); err != nil {
			serveError(w, err.Error(), 500)
			return
		}
		// 规格类 md 落到 01-设计（design 可消费）
		if strings.Contains(name, "操典") || strings.Contains(name, "规格") || strings.Contains(name, "验收") {
			_ = os.MkdirAll(filepath.Join(pdir, "01-设计"), 0o755)
			_ = os.WriteFile(filepath.Join(pdir, "01-设计", name), buf, 0o644)
		}
		pushLog("项目 %s：md %s 已存档（%d 字节）", proj, name, len(buf))
	case "image":
		buf, _ := io.ReadAll(file)
		name := fmt.Sprintf("现场-%d%s", time.Now().Unix(), safeExt(hdr.Filename, ".png"))
		if err := os.WriteFile(filepath.Join(pdir, "materials", name), buf, 0o644); err != nil {
			serveError(w, err.Error(), 500)
			return
		}
		pushLog("项目 %s：截图 %s 已存档（%d KB）", proj, name, len(buf)/1024)
	default:
		serveError(w, "kind 必须是 zip/md/image", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "dir": pdir})
}

// serveRoot —— 数据根目录（serve 子目录），所有项目的落盘父目录
func serveRoot() string {
	wd, _ := os.Getwd()
	return filepath.Join(wd, "serve", "projects")
}

// unrarInto —— r26：解压 RAR（rar4/rar5，纯 Go 解码），含 zip-slip 同款防护。
// rar 需要随机访问，与 zip 同策略先落临时文件。
func unrarInto(r io.Reader, dest string) error {
	tmp, err := os.CreateTemp("", "df-*.rar")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, r); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	rfs, err := rardecode.OpenFS(tmp.Name(), rardecode.MaxReadFileSize(1<<30))
	if err != nil {
		return fmt.Errorf("不是有效的 rar（%v）", err)
	}
	_ = os.MkdirAll(dest, 0o755)
	return fs.WalkDir(rfs, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		// rar 内路径走 fs.FS 校验（..、绝对路径在 OpenFS 层即被拒）
		target := filepath.Join(dest, filepath.FromSlash(p))
		if !strings.HasPrefix(target, filepath.Clean(dest)+string(os.PathSeparator)) && target != filepath.Clean(dest) {
			return fmt.Errorf("rar 内含越界路径 %q", p)
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		_ = os.MkdirAll(filepath.Dir(target), 0o755)
		src, err := rfs.Open(p)
		if err != nil {
			return err
		}
		defer src.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, src)
		return err
	})
}

// unzipInto —— zip 解压进项目目录（zip-slip 防护：拒绝 .. 路径逃逸）
func unzipInto(r io.Reader, dest string) error {
	// zip 先落临时文件再解压（zip.Reader 需要 ReaderAt）
	tmp, err := os.CreateTemp("", "df-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, r); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	zr, err := zip.OpenReader(tmp.Name())
	if err != nil {
		return err
	}
	defer zr.Close()
	_ = os.MkdirAll(dest, 0o755)
	for _, f := range zr.File {
		name := filepath.Clean(f.Name)
		if strings.HasPrefix(name, "..") || filepath.IsAbs(name) {
			return fmt.Errorf("zip 内含非法路径 %q（zip slip 拦截）", f.Name)
		}
		target := filepath.Join(dest, name)
		if !strings.HasPrefix(target, filepath.Clean(dest)+string(os.PathSeparator)) && target != filepath.Clean(dest) {
			return fmt.Errorf("zip 内含越界路径 %q", f.Name)
		}
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		_ = os.MkdirAll(filepath.Dir(target), 0o755)
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			out.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// safeName —— 产物文件名防护（拦路径分隔符/..，产物下载的唯一合法入口）
func safeName(name, def string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(c rune) rune {
		if c == '/' || c == '\\' || c == ':' || c == '*' || c == '?' || c == '"' || c == '<' || c == '>' || c == '|' {
			return '-'
		}
		return c
	}, name)
	if name == "" || name == "." {
		return def
	}
	return name
}

// safeExt —— 扩展名白名单校验，非法扩展回退默认
func safeExt(name, def string) string {
	e := strings.ToLower(filepath.Ext(name))
	switch e {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return e
	}
	return def
}

// ---- 项目列表 ----

// handleProjects —— GET /api/projects：项目清单 + 各项目阶段进度（流水条数据源）
func handleProjects(w http.ResponseWriter, r *http.Request) {
	root := serveRoot()
	ents, _ := os.ReadDir(root)
	var list []map[string]any
	for _, e := range ents {
		// 注意：junction/软链导入的项目，DirEntry.IsDir() 为 false，
		// 必须用 os.Stat（跟随链接）判断——否则导入的项目不显示
		pdir := filepath.Join(root, e.Name())
		st, err := os.Stat(pdir)
		if err != nil || !st.IsDir() {
			continue
		}
		item := map[string]any{"name": e.Name(), "running": runningStage != "" && runningProj == e.Name()}
		if b, err := os.ReadFile(filepath.Join(pdir, "state.json")); err == nil {
			var st map[string]any
			if json.Unmarshal(b, &st) == nil {
				item["state"] = st
			}
		}
		list = append(list, item)
	}
	serveJSON(w, map[string]any{"ok": true, "projects": list})
}

// ---- 阶段执行（子进程复用 CLI） ----

var runStages = map[string]bool{"init": true, "design": true, "approve": true, "build": true, "audit": true, "mutate": true, "report": true, "reset": true, "doctor": true}

// handleRun —— POST /api/run：启动阶段子进程（互斥：同时只跑一个）；启动前按档案 model 写项目 devflow.json（模型选择真源）
func handleRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Project string `json:"project"`
		Stage   string `json:"stage"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		serveError(w, "参数错误", 400)
		return
	}
	req.Project = filepath.Base(strings.TrimSpace(req.Project))
	if !runStages[req.Stage] {
		serveError(w, "未知阶段 "+req.Stage, 400)
		return
	}
	serveMu.Lock()
	if runningStage != "" {
		serveMu.Unlock()
		serveError(w, "有任务在跑（"+runningProj+" / "+runningStage+"），先停止或等待完成", 409)
		return
	}
	runningStage, runningProj = req.Stage, req.Project
	ctx, cancel := context.WithCancel(context.Background())
	cancelRun = cancel
	serveMu.Unlock()

	pdir := filepath.Join(serveRoot(), req.Project)
	if req.Stage != "init" {
		if _, err := os.Stat(filepath.Join(pdir, "devflow.json")); err != nil {
			serveMu.Lock()
			runningStage = ""
			cancelRun = nil
			serveMu.Unlock()
			serveError(w, "项目 "+req.Project+" 未初始化（先上传 zip 或 init）", 400)
			return
		}
	}

	// r30：模型选择真源——按当前档案 model 更新项目 devflow.json（audit_model 不动）
	byokMu.Lock()
	curModel := byokModel
	byokMu.Unlock()
	if curModel != "" {
		if b, err := os.ReadFile(filepath.Join(pdir, "devflow.json")); err == nil {
			var cfgMap map[string]any
			if json.Unmarshal(b, &cfgMap) == nil && cfgMap["model"] != curModel {
				cfgMap["model"] = curModel
				if nb, err := json.MarshalIndent(cfgMap, "", "  "); err == nil {
					if werr := os.WriteFile(filepath.Join(pdir, "devflow.json"), nb, 0o644); werr == nil {
						pushLog("模型切换：%s → %s（已写入项目 devflow.json）", req.Project, curModel)
					}
				}
			}
		}
	}

	exe, err := os.Executable()
	if err != nil {
		serveError(w, err.Error(), 500)
		return
	}
	args := []string{req.Stage, pdir}
	if req.Stage == "approve" && req.Note != "" {
		args = append(args, "-m", req.Note)
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = pdir
	cmd.Env = byokEnv(os.Environ())
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		serveMu.Lock()
		runningStage = ""
		cancelRun = nil
		serveMu.Unlock()
		serveError(w, "启动失败："+err.Error(), 500)
		return
	}
	pushLog("▶ %s %s（pid %d）—— %s", req.Stage, req.Project, cmd.Process.Pid, time.Now().Format("15:04:05"))
	go func() {
		scanLines(stdout)
		scanLines(stderr)
		_ = cmd.Wait()
		serveMu.Lock()
		st := runningStage
		runningStage = ""
		cancelRun = nil
		serveMu.Unlock()
		cancel()
		pushLog("■ %s %s 结束（exit=%d）", st, req.Project, cmd.ProcessState.ExitCode())
	}()
	serveJSON(w, map[string]any{"ok": true, "stage": req.Stage})
}

// handleStop —— POST /api/stop：停止当前运行（cancelRun → 子进程被杀，state 保持）
func handleStop(w http.ResponseWriter, r *http.Request) {
	serveMu.Lock()
	defer serveMu.Unlock()
	if cancelRun == nil {
		serveError(w, "没有运行中的任务", 400)
		return
	}
	pushLog("⏹ 人工停止 %s %s", runningStage, runningProj)
	cancelRun()
	serveJSON(w, map[string]any{"ok": true})
}

// byokEnv —— 子进程环境变量注入：把档案的端点/key 传给管道（key 只经内存，不落盘）
func byokEnv(base []string) []string {
	byokMu.Lock()
	defer byokMu.Unlock()
	env := base
	if byokKey != "" {
		env = append(env, "LLM_API_KEY="+byokKey, "DEEPSEEK_API_KEY="+byokKey)
	}
	if byokBase != "" {
		env = append(env, "DEEPSEEK_BASE_URL="+byokBase)
	}
	return env
}

// scanLines —— 子进程 stdout 逐行扫描：▶ 进度行转日志 + 里程碑行推流水条
func scanLines(rd io.Reader) {
	if rd == nil {
		return
	}
	buf := make([]byte, 0, 64*1024)
	chunk := make([]byte, 32*1024)
	for {
		n, err := rd.Read(chunk)
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			for {
				idx := -1
				for i, c := range buf {
					if c == '\n' {
						idx = i
						break
					}
				}
				if idx < 0 {
					if len(buf) > 256*1024 { // 无换行的超长行截断广播
						broadcast(string(buf[:256*1024]))
						buf = buf[:0]
					}
					break
				}
				line := strings.TrimRight(string(buf[:idx]), "\r")
				if line != "" {
					broadcast(line)
				}
				buf = buf[idx+1:]
			}
		}
		if err != nil {
			if len(buf) > 0 {
				broadcast(string(buf))
			}
			return
		}
	}
}

// ---- SSE ----

func handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		serveError(w, "SSE 不支持", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch := make(chan string, 256)
	logSubMu.Lock()
	for _, l := range logRing {
		fmt.Fprintf(w, "data: %s\n\n", l)
	}
	logSubs[ch] = true
	logSubMu.Unlock()
	fl.Flush()
	defer func() {
		logSubMu.Lock()
		delete(logSubs, ch)
		logSubMu.Unlock()
	}()
	for {
		select {
		case <-r.Context().Done():
			return
		case line := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", line)
			fl.Flush()
		}
	}
}

// ---- 状态读取 ----

func handleState(w http.ResponseWriter, r *http.Request) {
	proj := filepath.Base(r.URL.Query().Get("project"))
	pdir := filepath.Join(serveRoot(), proj)
	b, err := os.ReadFile(filepath.Join(pdir, "state.json"))
	if err != nil {
		serveError(w, "无 state.json（先跑 init/design）", 404)
		return
	}
	var st map[string]any
	if json.Unmarshal(b, &st) == nil {
		// r28：report 完成检测（00-报告 目录有产物）
		if ents, _ := os.ReadDir(filepath.Join(pdir, "00-报告")); len(ents) > 0 {
			st["report_done"] = true
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(st)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(b)
}

// ---- 环境体检 + 一键安装 ----

type EnvItem struct {
	Tool    string `json:"tool"`
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Need    string `json:"need"`
}

func envCheck() []EnvItem {
	items := []EnvItem{
		{Tool: "go", Name: "Go 工具链", Need: "≥1.22（build/vet/test 必需）"},
		{Tool: "node", Name: "Node.js", Need: "goframe-vite 档 npm 构建用"},
		{Tool: "npm", Name: "npm", Need: "同上"},
		{Tool: "gcc", Name: "gcc", Need: "-race 检测用"},
	}
	for i := range items {
		p, err := exec.LookPath(items[i].Tool)
		if err != nil {
			continue
		}
		items[i].OK = true
		arg := "--version"
		if items[i].Tool == "go" {
			arg = "version" // go 不认 --version；npm 用 --version（version 会输出 JSON 多行）
		}
		if out, err := exec.Command(p, arg).CombinedOutput(); err == nil {
			items[i].Version = firstLine(strings.TrimSpace(string(out)))
			if items[i].Tool == "go" {
				items[i].Version = strings.TrimPrefix(items[i].Version, "go version ")
			}
		}
	}
	return items
}

// handleEnv —— GET /api/env：环境体检（go/gcc/git 在位情况）——体检卡片数据源
func handleEnv(w http.ResponseWriter, r *http.Request) {
	serveJSON(w, map[string]any{"ok": true, "items": envCheck(), "os": runtime.GOOS})
}

var installers = map[string][]string{
	"go":   {"GoLang.Go", "golang"},
	"node": {"OpenJS.NodeJS.LTS", "nodejs"},
	"npm":  {"OpenJS.NodeJS.LTS", "nodejs"},
	"gcc":  {"BrechtSanders.WinLibs.POSIX.UCRT", "build-essential"},
}

// handleEnvInstall —— POST /api/env/install：缺件一键安装（winget 批量）
func handleEnvInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tool string `json:"tool"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(installers[req.Tool]) == 0 {
		serveError(w, "tool 必须是 go/node/npm/gcc", 400)
		return
	}
	ids := installers[req.Tool]
	go func() {
		pushLog("🔧 开始安装 %s（%s）……系统可能弹出 UAC 确认框，请人工确认", req.Tool, ids[0])
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			if _, err := exec.LookPath("winget"); err == nil {
				cmd = exec.Command("winget", "install", "--id", ids[0], "-e", "--silent",
					"--accept-package-agreements", "--accept-source-agreements")
			} else {
				pushLog("  winget 不在 PATH——请手动安装 %s 后重试（Windows 10 1809+ 自带 winget）", req.Tool)
				return
			}
		} else {
			cmd = exec.Command("sudo", "apt-get", "install", "-y", ids[1])
		}
		out, err := cmd.CombinedOutput()
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if strings.TrimSpace(l) != "" {
				pushLog("  | %s", strings.TrimSpace(l))
			}
		}
		if err != nil {
			pushLog("❌ %s 安装未完成：%v——可换手动安装（Go 走 golang.google.cn/dl，Node 走 npmmirror.com/mirrors/node）", req.Tool, err)
			return
		}
		pushLog("✅ %s 安装完成，复检中……（提示：新装工具链需要重启工作台进程才会进 PATH）", req.Tool)
		for _, it := range envCheck() {
			if it.Tool == req.Tool {
				if it.OK {
					pushLog("  复检：%s ✅ %s", it.Tool, it.Version)
				} else {
					pushLog("  复检：%s 仍未在 PATH——请重启工作台后复检", req.Tool)
				}
			}
		}
	}()
	serveJSON(w, map[string]any{"ok": true})
}

// ---- 模型列表（r30：从端点拉取，OpenAI 兼容 /models） ----

func handleModels(w http.ResponseWriter, r *http.Request) {
	byokMu.Lock()
	base, key := byokBase, byokKey
	byokMu.Unlock()
	if base == "" || key == "" {
		serveJSON(w, map[string]any{"ok": true, "models": []string{}, "error": "先保存端点与 key（配置档案）"})
		return
	}
	client := &http.Client{Timeout: 12 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, base+"/models", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		serveJSON(w, map[string]any{"ok": true, "models": []string{}, "error": "拉取失败：" + err.Error() + "（可手填模型名）"})
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var parsed struct {
		Data []struct {
			ID           string `json:"id"`
			Architecture struct {
				InputModalities []string `json:"input_modalities"`
			} `json:"architecture"`
			Providers []struct {
				Vision bool `json:"vision"`
			} `json:"providers"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &parsed) != nil || len(parsed.Data) == 0 {
		serveJSON(w, map[string]any{"ok": true, "models": []string{}, "error": "端点未返回标准 /models 列表（可手填模型名）"})
		return
	}
	models := make([]string, 0, len(parsed.Data))
	visionMap := map[string]bool{}
	for _, m := range parsed.Data {
		if m.ID == "" {
			continue
		}
		models = append(models, m.ID)
		// r40：图像输入能力——官方元数据优先（input_modalities 含 image 或 providers.vision）
		isVision := false
		for _, mod := range m.Architecture.InputModalities {
			if strings.EqualFold(mod, "image") {
				isVision = true
				break
			}
		}
		if !isVision {
			for _, pv := range m.Providers {
				if pv.Vision {
					isVision = true
					break
				}
			}
		}
		visionMap[m.ID] = isVision
	}
	sort.Strings(models)
	byokMu.Lock()
	lastModelCache = models
	lastModelVision = visionMap
	byokMu.Unlock()
	pushLog("已拉取模型列表：%d 个（来自端点 /models）", len(models))
	// r40 分工表：三角色各用谁，一眼看清
	vmodel := pickVLMModel(models)
	if vmodel == "" {
		pushLog("🧭 分工表：主模型 %s（档案指定）· 大脑 %s · 截图转写 ⚠ 端点无 vision 模型（可 set DEVFLOW_VLM_MODEL 手动指定）", byokModel, osGetenvDefault("DEVFLOW_BRAIN_MODEL", "GLM-5.3-Flash"))
	} else {
		pushLog("🧭 分工表：主模型 %s（档案指定）· 大脑 %s · 截图转写 %s（vision✓）", byokModel, osGetenvDefault("DEVFLOW_BRAIN_MODEL", "GLM-5.3-Flash"), vmodel)
	}
	serveJSON(w, map[string]any{"ok": true, "models": models})
}

// ---- BYOK 配置（仅内存） ----

func handleConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaseURL string `json:"baseURL"`
		APIKey  string `json:"apiKey"`
		Model   string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		serveError(w, "参数错误", 400)
		return
	}
	byokMu.Lock()
	if req.BaseURL != "" {
		byokBase = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	}
	if req.APIKey != "" {
		byokKey = strings.TrimSpace(req.APIKey)
	}
	if req.Model != "" {
		byokModel = strings.TrimSpace(req.Model)
	}
	set := byokKey != ""
	byokMu.Unlock()
	pushLog("模型配置已更新（接口地址=%s key=%s 模型=%s）",
		maskURL(byokBase), maskKey(set), byokModel)
	serveJSON(w, map[string]any{"ok": true, "keySet": set})
}

// handleConfigGet —— GET /api/config：读项目 devflow.json（脱敏展示）
func handleConfigGet(w http.ResponseWriter, r *http.Request) {
	byokMu.Lock()
	defer byokMu.Unlock()
	serveJSON(w, map[string]any{
		"ok": true, "baseURL": byokBase, "model": byokModel,
		"keySet": byokKey != "",
	})
}

func maskURL(u string) string {
	if len(u) > 48 {
		return u[:48] + "…"
	}
	return u
}

func maskKey(set bool) string {
	if set {
		return "已设置（不落盘）"
	}
	return "未设置"
}

// ---- 导入已有本地项目（r25） ----
//
// 场景：exe 同级已有的 devflow 项目（demo-02 等），不拷贝——
// Windows 用目录联接（mklink /J，免管理员权限），Unix 用软链，失败则深拷贝兜底。

func handleImport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		serveError(w, "参数错误", 400)
		return
	}
	name := filepath.Base(strings.TrimSpace(req.Name))
	src := strings.TrimSpace(req.Path)
	if name == "" || name == "." || strings.ContainsAny(name, "/\\") {
		serveError(w, "name 非法", 400)
		return
	}
	if src == "" {
		serveError(w, "path 不能为空（填本地项目目录，如 D:\\ai\\demo-02）", 400)
		return
	}
	absSrc, err := filepath.Abs(src)
	if err != nil {
		serveError(w, "path 非法", 400)
		return
	}
	// 必须是 devflow 项目（有 devflow.json 或 state.json）
	isProj := false
	for _, f := range []string{"devflow.json", "state.json"} {
		if _, err := os.Stat(filepath.Join(absSrc, f)); err == nil {
			isProj = true
			break
		}
	}
	if !isProj {
		serveError(w, absSrc+" 不是 devflow 项目目录（缺 devflow.json/state.json）", 400)
		return
	}
	dst := filepath.Join(serveRoot(), name)
	if _, err := os.Lstat(dst); err == nil {
		serveError(w, "工作台已有同名项目 "+name+"（换名导入，或删除 serve/projects/"+name+"）", 400)
		return
	}
	if err := linkDir(absSrc, dst); err != nil {
		serveError(w, "导入失败："+err.Error(), 500)
		return
	}
	pushLog("📥 已导入项目 %s ← %s（目录联接，不占双倍磁盘）", name, absSrc)
	serveJSON(w, map[string]any{"ok": true, "dir": dst})
}

func linkDir(src, dst string) error {
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", dst, src).CombinedOutput()
		if err != nil {
			if cpErr := copyTree(src, dst); cpErr != nil {
				return fmt.Errorf("mklink 失败（%s）且拷贝兜底失败（%v）", strings.TrimSpace(string(out)), cpErr)
			}
			return nil
		}
		return nil
	}
	if err := os.Symlink(src, dst); err != nil {
		return copyTree(src, dst)
	}
	return nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}

// ---- 人工指令通道（聊天） ----
//
// 路由规则（与设计稿一致）：
//   design 阶段 + 已有冻结规格 → 写 01-设计/审查意见.md（管道现成修订入口）
//   批准门 → 前端给 approve/-m 按钮，note 直接进 approve -m
//   其余 → 存档消息流（前端可见），等阶段结束人工处理

func handleChat(w http.ResponseWriter, r *http.Request) {
	// r32：支持 multipart（text + image 截图）与 JSON 两种提交
	var text, projName string
	var imageData []byte
	var mime string
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/") {
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			serveError(w, "表单解析失败", 400)
			return
		}
		text = r.FormValue("text")
		projName = r.FormValue("project")
		if fh, hdr, err := r.FormFile("image"); err == nil {
			mime = hdr.Header.Get("Content-Type")
			if mime == "" || !strings.HasPrefix(mime, "image/") {
				mime = "image/png"
			}
			imageData, _ = io.ReadAll(io.LimitReader(fh, 12<<20))
			fh.Close()
		}
	} else {
		var req struct {
			Project string `json:"project"`
			Text    string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			serveError(w, "参数错误", 400)
			return
		}
		text = req.Text
		projName = req.Project
	}
	if strings.TrimSpace(text) == "" && len(imageData) == 0 {
		serveError(w, "text 与 image 不能同时为空", 400)
		return
	}
	proj := filepath.Base(strings.TrimSpace(projName))
	pdir := filepath.Join(serveRoot(), proj)
	pushLog("📩 指令收到：项目 %s · 文字 %d 字 · 图 %d 字节（%s）", proj, len([]rune(text)), len(imageData), mime)

	// r32：截图 → VLM 转写 → 现场文字段（与指令一起进指令箱）
	scene := ""
	if len(imageData) > 0 {
		byokMu.Lock()
		vbase, vkey := byokBase, byokKey
		byokMu.Unlock()
		// r42 转写重试链：候选最多 3 个，一个失败自动换下一个——不再一次失败就放弃
		cands := vlmCandidates(lastModelCache)
		// r47：缓存空（重启后后台拉模型还没完成就发图）→ 同步拉一次再取候选，消除竞态
		if len(cands) == 0 {
			fetchModelsIntoCache(vbase, vkey)
			cands = vlmCandidates(lastModelCache)
		}
		if len(cands) == 0 {
			names := lastModelCache
			if len(names) > 12 {
				names = names[:12]
			}
			pushLog("⚠ 未探测到多模态模型——端点现有：%v", names)
		} else {
			var lastErr error
			scene = ""
			for i, cm := range cands {
				pushLog("📸 转写尝试 %d/%d：%s", i+1, len(cands), cm)
				out, err := vlmTranscribe(vbase, vkey, cm, imageData, mime)
				if err != nil {
					lastErr = err
					pushLog("⚠ %s 转写失败：%v——换下一个候选", cm, err)
					continue
				}
				if strings.TrimSpace(out) == "" {
					lastErr = fmt.Errorf("返回空内容")
					pushLog("⚠ %s 返回空内容——换下一个候选", cm)
					continue
				}
				scene = strings.TrimSpace(out)
				pushLog("📸 截图已转写（%s · %d 字）", cm, len([]rune(scene)))
				break
			}
			if scene == "" && lastErr != nil {
				pushLog("⚠ 全部 %d 个候选失败——文字指令照常处理；最后错误：%v", len(cands), lastErr)
			}
		}
		// 截图存档（materials 目录，与现场截图同规）
		_ = os.MkdirAll(filepath.Join(pdir, "materials"), 0o755)
		name := fmt.Sprintf("指令-%d%s", time.Now().Unix(), safeExt("x."+strings.TrimPrefix(mime, "image/"), ".png"))
		_ = os.WriteFile(filepath.Join(pdir, "materials", name), imageData, 0o644)
	}

	composed := strings.TrimSpace(text)
	if scene != "" {
		// r42：语义中性——截图可能是报错现场，也可能是参考设计（项目里没有的东西），
		// VLM 输出首行自带【报错现场】/【参考设计】类型标注，下游（大脑/修复轮）按标注理解
		composed += "\n\n【截图解读（VLM）】\n" + scene
	}
	if composed == "" {
		serveError(w, "无可处理内容", 400)
		return
	}

	serveMu.Lock()
	busy := runningStage != ""
	serveMu.Unlock()

	// r33：调度大脑接管——截图消息同样过大脑（大脑能读到转写现场，回话带实质解读）
	// r52：me 气泡显示文本与大脑输入分离——显示用轻量标注（📎 附件提示），大脑收完整 composed
	displayMsg := strings.TrimSpace(text)
	if len(imageData) > 0 {
		displayMsg += "\n📎 [已附截图——已转写并交给大脑解读]"
	}
	if displayMsg == "" {
		displayMsg = "（仅截图）"
	}
	appendChat(proj, "me", displayMsg, "thinking")
	serveJSON(w, map[string]any{"ok": true, "route": "thinking", "busy": busy})
	go brainRoute(proj, composed)
}

// brainRoute —— 大脑决策→执行→bot 回话（goroutine 内跑）
func brainRoute(proj, userText string) {
	dec, err := brainDecide(brainSnapshot(proj), userText)
	if err != nil {
		pushLog("🧠 大脑降级（%v）——走关键词兜底", err)
		brainFallback(proj, userText)
		return
	}
	pdir := filepath.Join(serveRoot(), proj)
	reply := dec.Reply
	if reply == "" {
		reply = "已执行：" + dec.Action
	}
	switch dec.Action {
	case "run_stage":
		stage := dec.Stage
		valid := map[string]bool{"design": true, "build": true, "audit": true, "mutate": true, "report": true}
		if !valid[stage] {
			if next, e := calcNextStage(pdir); e == nil {
				stage = next
			}
		}
		serveMu.Lock()
		busyNow := runningStage != ""
		serveMu.Unlock()
		if busyNow {
			appendChat(proj, "bot", "现在有任务在跑（"+runningStage+"），不能同时启动 "+stage+"。要停止请说「停止」。", "")
			return
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			_ = runStageInternal(proj, stage)
		}()
		appendChat(proj, "bot", reply+"（正在启动 "+stage+"）", "run")
		pushLog("🧠 大脑 → run_stage %s", stage)
	case "stop":
		serveMu.Lock()
		has := cancelRun != nil
		if has {
			pushLog("🧠 大脑 → stop（%s %s）", runningStage, runningProj)
			cancelRun()
		}
		serveMu.Unlock()
		appendChat(proj, "bot", reply+map[bool]string{true: "（已停止）", false: "（当前没有运行中的任务）"}[has], "")
	case "queue_note":
		_ = os.MkdirAll(pdir, 0o755)
		noteText := dec.Text
		if noteText == "" {
			noteText = userText
		}
		line := fmt.Sprintf("\n## 工作台指令 %s\n\n%s\n", time.Now().Format("2006-01-02 15:04"), noteText)
		_ = os.WriteFile(filepath.Join(pdir, "人工指令.md"), appendOrNew(pdir, filepath.Join(pdir, "人工指令.md"), line), 0o644)
		appendChat(proj, "bot", reply+"\n（已排队——下一修复轮注入）", "queued")
		pushLog("🧠 大脑 → queue_note")
	case "review_note":
		opdir := filepath.Join(pdir, "01-设计")
		_ = os.MkdirAll(opdir, 0o755)
		line := fmt.Sprintf("\n## 工作台指令 %s\n\n%s\n", time.Now().Format("2006-01-02 15:04"), dec.Text)
		_ = os.WriteFile(filepath.Join(opdir, "审查意见.md"), appendOrNew(opdir, filepath.Join(opdir, "审查意见.md"), line), 0o644)
		appendChat(proj, "bot", reply+"（已写入审查意见.md）", "design_review")
		pushLog("🧠 大脑 → review_note")
	case "answer":
		appendChat(proj, "bot", dec.Text, "")
	default:
		appendChat(proj, "bot", reply, "archived")
	}
}

// brainFallback —— 大脑不可用时的关键词兜底（继承 r31 行为）
func brainFallback(proj, userText string) {
	pdir := filepath.Join(serveRoot(), proj)
	serveMu.Lock()
	busy := runningStage != ""
	runningNow := runningStage
	serveMu.Unlock()
	hit := false
	for _, kw := range []string{"继续", "接着跑", "继续跑", "下一步", "接着做", "继续做"} {
		if strings.Contains(userText, kw) {
			hit = true
			break
		}
	}
	if hit && !busy && curProjValid(proj) {
		if next, err := calcNextStage(pdir); err == nil {
			go func() { time.Sleep(300 * time.Millisecond); _ = runStageInternal(proj, next) }()
			appendChat(proj, "bot", "（兜底路由）已触发下一阶段 "+next, "run")
			return
		}
	}
	if strings.Contains(userText, "停止") && busy {
		serveMu.Lock()
		if cancelRun != nil {
			cancelRun()
		}
		serveMu.Unlock()
		appendChat(proj, "bot", "（兜底路由）已停止 "+runningNow, "")
		return
	}
	route := "archived"
	if m, _ := filepath.Glob(filepath.Join(pdir, "01-设计", "验收操典*.md")); len(m) > 0 || hasSpec(pdir) {
		opdir := filepath.Join(pdir, "01-设计")
		_ = os.MkdirAll(opdir, 0o755)
		line := fmt.Sprintf("\n## 工作台指令 %s\n\n%s\n", time.Now().Format("2006-01-02 15:04"), userText)
		_ = os.WriteFile(filepath.Join(opdir, "审查意见.md"), appendOrNew(opdir, filepath.Join(opdir, "审查意见.md"), line), 0o644)
		route = "design_review"
	}
	appendChat(proj, "bot", "（大脑暂不可用，已按静态规则处理）", route)
}

// runStageInternal —— serve 内部直接启动阶段子进程（复用 handleRun）
func runStageInternal(proj, stage string) error {
	r := &http.Request{Method: http.MethodPost, URL: mustURL("/api/run"), Header: http.Header{}}
	bodyBytes, _ := json.Marshal(map[string]string{"project": proj, "stage": stage})
	r.Body = io.NopCloser(strings.NewReader(string(bodyBytes)))
	w := &captureWriter{}
	handleRun(w, r)
	return nil
}

type captureWriter struct{ hdr http.Header }

func (c *captureWriter) Header() http.Header {
	if c.hdr == nil {
		c.hdr = http.Header{}
	}
	return c.hdr
}
func (c *captureWriter) Write(b []byte) (int, error) { return len(b), nil }
func (c *captureWriter) WriteHeader(int)             {}

// mustURL —— 解析内部路径（恒成功）
func mustURL(p string) *url.URL {
	u, _ := url.Parse(p)
	return u
}

// appendOrNew —— 审查意见/人工指令追加写：文件不存在时补标题头
func appendOrNew(dir, file, addition string) []byte {
	if old, err := os.ReadFile(file); err == nil {
		return append(old, []byte(addition)...)
	}
	return []byte("# 审查意见（工作台人工指令通道写入）\n" + addition)
}

// hasSpec —— 项目是否有可修订规格（验收操典*.md 或 规格*.md——r31 对齐冻结基线文件名）
func hasSpec(pdir string) bool {
	ents, err := os.ReadDir(filepath.Join(pdir, "01-设计"))
	if err != nil {
		return false
	}
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".md") &&
			(strings.HasPrefix(e.Name(), "验收操典") || strings.HasPrefix(e.Name(), "规格")) {
			return true
		}
	}
	return false
}

// appendChat —— 聊天消息落盘（jsonl 追加）+ SSE 实时广播（r35）
func appendChat(proj, who, text, route string) {
	_ = os.MkdirAll(filepath.Join(serveRoot(), proj), 0o755)
	f := filepath.Join(serveRoot(), proj, "messages.jsonl")
	t := time.Now().Format("15:04:05")
	b, _ := json.Marshal(map[string]string{"t": t, "who": who, "text": text, "route": route})
	_ = os.WriteFile(f, append(serveReadFile(f), append(b, '\n')...), 0o644)
	// r35：聊天消息 SSE 实时推送（事件带类型，前端分流日志/聊天）
	// r52：广播补 project + t——前端按项目过滤防串台（多项目同开时 A 项目回话不再混进 B 项目），
	// 时间戳让前端聊天气泡直接渲染，不依赖全量重拉
	ev, _ := json.Marshal(map[string]string{"type": "chat", "project": proj, "t": t, "who": who, "text": text, "route": route})
	logSubMu.Lock()
	for ch := range logSubs {
		select {
		case ch <- string(ev):
		default:
		}
	}
	logSubMu.Unlock()
}

// serveReadFile —— 读文件容错（不存在返回空而非报错——jsonl 追加场景常用）
func serveReadFile(f string) []byte {
	b, _ := os.ReadFile(f)
	return b
}

// handleChatGet —— GET /api/chat：聊天记录回放（messages.jsonl → 前端渲染）
func handleChatGet(w http.ResponseWriter, r *http.Request) {
	proj := filepath.Base(r.URL.Query().Get("project"))
	b, err := os.ReadFile(filepath.Join(serveRoot(), proj, "messages.jsonl"))
	if err != nil {
		serveJSON(w, map[string]any{"ok": true, "messages": []any{}})
		return
	}
	var list []map[string]string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]string
		if json.Unmarshal([]byte(l), &m) == nil {
			list = append(list, m)
		}
	}
	serveJSON(w, map[string]any{"ok": true, "messages": list})
}

// ---- 产物下载 ----

func handleArtifact(w http.ResponseWriter, r *http.Request) {
	proj := filepath.Base(r.URL.Query().Get("project"))
	name := safeName(r.URL.Query().Get("name"), "")
	if name == "" {
		serveError(w, "name 非法", 400)
		return
	}
	p := filepath.Join(serveRoot(), proj, name)
	if !strings.HasPrefix(p, filepath.Clean(serveRoot())+string(os.PathSeparator)) {
		serveError(w, "路径越界", 400)
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		serveError(w, "文件不存在", 404)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(b)
}

// ---- 公共 ----

func serveJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func serveError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}

// ---- r31：下一阶段计算（流水条同源规则） ----

// calcNextStage —— 按 state.json 真实进度算下一阶段：design→build→audit→mutate→report
func calcNextStage(pdir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(pdir, "state.json"))
	if err != nil {
		return "", fmt.Errorf("无 state.json")
	}
	var st struct {
		Stage          string `json:"stage"`
		FrozenBaseline string `json:"frozen_baseline"`
		Build          struct {
			Green bool `json:"green"`
		} `json:"build"`
		Mutate struct {
			Total int `json:"total"`
		} `json:"mutate"`
		AuditVerdict string `json:"audit_verdict"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return "", err
	}
	in := func(s string, list ...string) bool {
		for _, x := range list {
			if s == x {
				return true
			}
		}
		return false
	}
	designDone := st.FrozenBaseline != "" || in(st.Stage, "approved", "build", "verified", "audited")
	buildDone := st.Build.Green || in(st.Stage, "verified", "audited")
	auditDone := st.AuditVerdict != "" || st.Stage == "audited"
	mutateDone := st.Mutate.Total > 0
	switch {
	case !designDone:
		return "design", nil
	case !buildDone:
		return "build", nil
	case !auditDone:
		return "audit", nil
	case !mutateDone:
		return "mutate", nil
	default:
		return "report", nil
	}
}

// curProjValid —— 项目目录存在性检查（大脑触发运行前的防呆）
func curProjValid(proj string) bool {
	st, err := os.Stat(filepath.Join(serveRoot(), proj))
	return err == nil && st.IsDir()
}

// truncateRunes —— 按 rune 截断（中文安全）+ 省略号
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
