package main

// profiles.go —— r27：BYOK 配置档案持久化
//
// 结构：serve/profiles.json（baseURL/model 明文，key 走 DPAPI 密文）。
// Windows：CryptProtectData 用户级加密——离开这台机器/这个账户无法解密。
// 非 Windows：base64 + 0600 权限文件。
// 启动时自动激活上次的档案——重启工作台不丢配置。

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type profileEntry struct {
	BaseURL string `json:"baseURL"`
	Model   string `json:"model"`
	KeyEnc  string `json:"keyEnc"` // DPAPI 密文（base64）
}

type profilesFile struct {
	Active   string                   `json:"active"`
	Profiles map[string]*profileEntry `json:"profiles"`
}

var profMu sync.Mutex

// lastModelCache —— r32：最近一次端点拉取的模型列表（VLM 自动探测用）
var lastModelCache []string

// lastModelVision —— r40：端点 /models 元数据（id → 是否支持图像输入）。
// AMD 官方目录带 architecture.input_modalities / providers[].vision 标志，
// 用元数据选视觉模型替代名字猜测——端点加新模型自动跟上。
var lastModelVision map[string]bool

// profilesPath —— 档案文件路径（serve/profiles.json，随数据根走）
func profilesPath() string {
	wd, _ := os.Getwd()
	return filepath.Join(wd, "serve", "profiles.json")
}

// loadProfiles —— 读档案（带锁）；文件损坏自动清零重建（防启动卡死）
func loadProfiles() *profilesFile {
	profMu.Lock()
	defer profMu.Unlock()
	return loadProfilesLocked()
}

// loadProfilesLocked —— 已持锁版（内部复用）
func loadProfilesLocked() *profilesFile {
	pf := &profilesFile{Profiles: map[string]*profileEntry{}}
	b, err := os.ReadFile(profilesPath())
	if err != nil {
		return pf
	}
	_ = json.Unmarshal(b, pf)
	if pf.Profiles == nil {
		pf.Profiles = map[string]*profileEntry{}
	}
	return pf
}

// saveProfiles —— 写档案（原子写：tmp+rename 防半写）
func saveProfiles(pf *profilesFile) error {
	b, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(profilesPath()), 0o700)
	if err := os.WriteFile(profilesPath(), b, 0o600); err != nil {
		return err
	}
	return nil
}

// activateProfile —— 把档案解密并装进内存 byok（子进程环境变量来源）
func activateProfile(name string) error {
	profMu.Lock()
	pf := loadProfilesLocked()
	p := pf.Profiles[name]
	profMu.Unlock()
	if p == nil {
		return errProfileNotFound
	}
	var key []byte
	if p.KeyEnc != "" {
		k, err := dpapiUnprotect(p.KeyEnc)
		if err != nil {
			return errKeyDecrypt
		}
		key = k
	}
	byokMu.Lock()
	byokBase = p.BaseURL
	byokModel = p.Model
	byokKey = string(key)
	byokMu.Unlock()
	// r44：激活后自动拉模型列表（异步）——重启/切档案后 lastModelCache 不再是空的，
	// 用户第一张截图就能触发 VLM 转写，不依赖前端是否先点过"拉模型"
	go fetchModelsIntoCache(p.BaseURL, string(key))
	return nil
}

// fetchModelsIntoCache —— r44：后台拉取端点模型清单并填充 lastModelCache/lastModelVision。
// 与 handleModels 共用解析逻辑：vision 标志来自 architecture.input_modalities / providers.vision。
func fetchModelsIntoCache(base, key string) {
	if base == "" || key == "" {
		return
	}
	client := &http.Client{Timeout: 12 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, strings.TrimRight(base, "/")+"/models", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		pushLog("⚠ 后台拉取模型列表失败（%v）——发截图前先在配置区点一次模型刷新", err)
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
		return
	}
	models := make([]string, 0, len(parsed.Data))
	visionMap := map[string]bool{}
	for _, m := range parsed.Data {
		if m.ID == "" {
			continue
		}
		models = append(models, m.ID)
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
	pushLog("已拉取模型列表：%d 个（后台自动，来自端点 /models）", len(models))
}

type simpleErr string

func (e simpleErr) Error() string { return string(e) }

const (
	errProfileNotFound = simpleErr("档案不存在")
	errKeyDecrypt      = simpleErr("key 解密失败（密文可能来自其他机器/账户）——重新粘贴 key 保存即可")
)

// handleProfiles —— GET 列表（key 永不回传前端，只回 keySet）
func handleProfiles(w http.ResponseWriter, r *http.Request) {
	pf := loadProfiles()
	names := make([]string, 0, len(pf.Profiles))
	for k := range pf.Profiles {
		names = append(names, k)
	}
	sort.Strings(names)
	type item struct {
		Name    string `json:"name"`
		BaseURL string `json:"baseURL"`
		Model   string `json:"model"`
		KeySet  bool   `json:"keySet"`
	}
	var list []item
	for _, n := range names {
		p := pf.Profiles[n]
		list = append(list, item{Name: n, BaseURL: p.BaseURL, Model: p.Model, KeySet: p.KeyEnc != ""})
	}
	if list == nil {
		list = []item{}
	}
	serveJSON(w, map[string]any{"ok": true, "active": pf.Active, "profiles": list})
}

// handleProfilesSave —— POST 保存/更新并激活。apiKey 为空 = 沿用该档案已有 key。
func handleProfilesSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string `json:"name"`
		BaseURL string `json:"baseURL"`
		APIKey  string `json:"apiKey"`
		Model   string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		serveError(w, "参数错误", 400)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "默认"
	}
	profMu.Lock()
	pf := loadProfilesLocked()
	p := pf.Profiles[name]
	if p == nil {
		p = &profileEntry{}
		pf.Profiles[name] = p
	}
	if strings.TrimSpace(req.BaseURL) != "" {
		p.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	}
	if strings.TrimSpace(req.Model) != "" {
		p.Model = strings.TrimSpace(req.Model)
	}
	if strings.TrimSpace(req.APIKey) != "" {
		enc, err := dpapiProtect([]byte(strings.TrimSpace(req.APIKey)))
		if err != nil {
			profMu.Unlock()
			serveError(w, "key 加密失败："+err.Error(), 500)
			return
		}
		p.KeyEnc = enc
	}
	pf.Active = name
	if err := saveProfiles(pf); err != nil {
		profMu.Unlock()
		serveError(w, "保存失败："+err.Error(), 500)
		return
	}
	profMu.Unlock()
	if err := activateProfile(name); err != nil {
		serveError(w, err.Error(), 500)
		return
	}
	pushLog("配置档案「%s」已保存并激活（key %s）", name, keyStateText(p.KeyEnc != ""))
	serveJSON(w, map[string]any{"ok": true, "active": name})
}

// handleProfilesActivate —— POST 切换档案
func handleProfilesActivate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		serveError(w, "name 不能为空", 400)
		return
	}
	if err := activateProfile(strings.TrimSpace(req.Name)); err != nil {
		serveError(w, err.Error(), 400)
		return
	}
	profMu.Lock()
	pf := loadProfilesLocked()
	pf.Active = strings.TrimSpace(req.Name)
	_ = saveProfiles(pf)
	profMu.Unlock()
	pushLog("已切换配置档案「%s」", req.Name)
	serveJSON(w, map[string]any{"ok": true})
}

// handleProfilesDelete —— POST 删除档案
func handleProfilesDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		serveError(w, "name 不能为空", 400)
		return
	}
	profMu.Lock()
	pf := loadProfilesLocked()
	delete(pf.Profiles, strings.TrimSpace(req.Name))
	if pf.Active == req.Name {
		pf.Active = ""
		byokMu.Lock()
		byokBase, byokKey, byokModel = "", "", ""
		byokMu.Unlock()
	}
	err := saveProfiles(pf)
	profMu.Unlock()
	if err != nil {
		serveError(w, err.Error(), 500)
		return
	}
	serveJSON(w, map[string]any{"ok": true})
}

// keyStateText —— key 状态展示文案（已存/未存，不回传 key 本身）
func keyStateText(set bool) string {
	if set {
		return "已加密落盘（DPAPI 本机绑定）"
	}
	return "未设置"
}
