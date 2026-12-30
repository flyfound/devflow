package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const feSpec = `## 2. 接口契约
2.1 ` + "`" + `GET /cart` + "`" + `：返回购物车。
2.2 ` + "`" + `POST /cart/items` + "`" + `：加入商品。
2.3 ` + "`" + `PUT /cart/items/{item_id}` + "`" + `：修改数量。
2.7 ` + "`" + `POST /cart/checkout` + "`" + `：结算。`

func feTempDir(t *testing.T, indexHTML string) string {
	t.Helper()
	dir := t.TempDir()
	web := filepath.Join(dir, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	if indexHTML != "" {
		if err := os.WriteFile(filepath.Join(web, "index.html"), []byte(indexHTML), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCheckFrontendContractDrift(t *testing.T) {
	dir := feTempDir(t, `fetch('/cart'); fetch('/api/wrong-thing');`)
	ok, msg := checkFrontend(dir, feSpec)
	if ok {
		t.Fatalf("引用未知接口必须判失败")
	}
	if !strings.Contains(msg, "契约漂移") || !strings.Contains(msg, "/api/wrong-thing") {
		t.Fatalf("提示应点名漂移路径: %s", msg)
	}
}

func TestCheckFrontendPrefixMatchOK(t *testing.T) {
	// '/cart/items/' + id 拼接形态：片段基路径是操典路径的前缀，必须放行
	dir := feTempDir(t, `fetch('/cart'); fetch('/cart/items/' + id).then(r=>r.json());`)
	ok, msg := checkFrontend(dir, feSpec)
	if !ok {
		t.Fatalf("前缀拼接形态不应误报: %s", msg)
	}
	if !strings.Contains(msg, "触达") {
		t.Fatalf("应输出触达统计: %s", msg)
	}
}

func TestCheckFrontendMissing(t *testing.T) {
	ok, msg := checkFrontend(feTempDir(t, ""), feSpec)
	if ok || !strings.Contains(msg, "web/index.html") {
		t.Fatalf("缺前端产物应失败: ok=%v msg=%s", ok, msg)
	}
}

func TestCheckFrontendStaticAssetsIgnored(t *testing.T) {
	dir := feTempDir(t, `<link href="style.css"><script src="/web/app.js"></script><script>fetch('/cart')</script>`)
	ok, msg := checkFrontend(dir, feSpec)
	if !ok {
		t.Fatalf("静态资源引用不应计入接口: %s", msg)
	}
}

func TestCheckFrontendNoSpecPaths(t *testing.T) {
	dir := feTempDir(t, `fetch('/whatever')`)
	ok, _ := checkFrontend(dir, "本操典没有接口定义节")
	if !ok {
		t.Fatalf("操典无接口路径时应跳过比对而非误杀")
	}
}
