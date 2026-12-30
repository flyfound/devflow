package main

// frontend_check.go —— V1.8 前端产物确定性校验
// 前端不是装饰：引用的接口路径必须 ⊆ 冻结操典定义的路径集（契约漂移=校验失败，走修复轮）
// 检测的是"页面触达操典接口"，不是 DOM 细节——DOM 用 mutate/人工验收兜底

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// specPathRe 从冻结操典提取接口路径（GET/POST/PUT/DELETE/PATCH 后跟 / 开头路径）
var specPathRe = regexp.MustCompile(`(?m)(?:GET|POST|PUT|DELETE|PATCH)\s+[` + "`" + `"']?(/[A-Za-z0-9_\-.:/${}]+)`)

// frontendRefRe 提取前端 html/js 里引号包裹的路径（含模板串片段）
var frontendRefRe = regexp.MustCompile(`['"` + "`" + `]((?:GET|POST|PUT|DELETE|PATCH)\s+)?(/[A-Za-z0-9_\-.:/${}]+)['"` + "`" + `]`)

var staticAssetRe = regexp.MustCompile(`(?i)\.(css|js|png|jpg|jpeg|gif|ico|svg|woff2?|ttf|map)$`)

// pathBase 归一化：剥掉 {占位} 段与尾部斜杠，得到可前缀比对的基路径
func pathBase(p string) string {
	p = strings.TrimSpace(p)
	if i := strings.Index(p, "{"); i > 0 {
		p = strings.TrimRight(p[:i], "/")
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		p = "/"
	}
	return p
}

// checkFrontend 校验 web/ 前端产物与操典接口契约的一致性
// 返回 (是否通过, 提示信息)
func checkFrontend(target string, spec string) (bool, string) {
	webDir := filepath.Join(target, "web")
	if _, err := os.Stat(filepath.Join(webDir, "index.html")); err != nil {
		return false, "缺少 web/index.html（前端层未产出）"
	}

	// 操典接口基路径集合
	specBases := map[string]bool{}
	for _, m := range specPathRe.FindAllStringSubmatch(spec, -1) {
		specBases[pathBase(m[1])] = true
	}
	if len(specBases) == 0 {
		return true, "操典未检出接口路径定义，跳过契约比对"
	}

	known := func(ref string) bool {
		b := pathBase(ref)
		if b == "/" {
			return true // 站点根路径不算接口引用
		}
		for base := range specBases {
			if b == base || strings.HasPrefix(base, b) || strings.HasPrefix(b, base) {
				return true
			}
		}
		return false
	}

	var refs []string
	walkErr := filepath.WalkDir(webDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(webDir, path)
		if strings.HasPrefix(filepath.ToSlash(rel), "node_modules/") {
			return nil // vite 档：跳过依赖目录
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".html", ".js", ".vue", ".ts":
			for _, m := range frontendRefRe.FindAllStringSubmatch(mustRead(path), -1) {
				p := m[2]
				if staticAssetRe.MatchString(p) || strings.HasPrefix(p, "/web/") {
					continue // 静态资源引用不算接口
				}
				refs = append(refs, p)
			}
		}
		return nil
	})
	if walkErr != nil {
		return false, "读取 web/ 目录失败：" + walkErr.Error()
	}

	var unknown []string
	seenRef := map[string]bool{}
	for _, r := range refs {
		if known(r) || seenRef[r] {
			continue
		}
		seenRef[r] = true
		unknown = append(unknown, r)
	}
	sort.Strings(unknown)
	if len(unknown) > 0 {
		return false, "前端引用了操典中不存在的接口路径（契约漂移，必须改回操典定义）：" + strings.Join(unknown, "、")
	}

	covered := map[string]bool{}
	for base := range specBases {
		for _, r := range refs {
			b := pathBase(r)
			if b == base || strings.HasPrefix(base, b) || strings.HasPrefix(b, base) {
				covered[base] = true
				break
			}
		}
	}
	return true, fmt.Sprintf("前端接口触达 %d/%d", len(covered), len(specBases))
}
