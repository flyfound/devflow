// main_test.go —— GoFrame race 安全测试模式
// 教训：GetListenedPort() 轮询与服务器启动存在 gf 内部数据竞争（-race 必报），
// 必须用"固定高位端口 + net.Dial 探测"模式替代。
package main_test

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"
	"github.com/gogf/gf/v2/os/gctx"
	"github.com/gogf/gf/v2/util/guid"

	"gfmini/internal/controller"
	_ "gfmini/internal/logic"
	"gfmini/internal/middleware"
)

// startServer 固定高位端口（PID 派生避免冲突）+ Dial 探测等待就绪
func startServer(t *testing.T) (base string, stop func()) {
	port := 30000 + os.Getpid()%20000
	s := g.Server(guid.S())
	s.SetDumpRouterMap(false)
	s.SetAccessLogEnabled(false)
	s.SetPort(port)
	s.Group("/", func(group *ghttp.RouterGroup) {
		group.Middleware(middleware.Response)
		group.Bind(controller.Cart{})
	})
	go s.Run()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return fmt.Sprintf("http://%s", addr), func() { _ = s.Shutdown() }
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("服务未在超时内启动")
	return "", func() {}
}

type envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func TestAddAndList(t *testing.T) {
	ctx := gctx.New()
	base, stop := startServer(t)
	defer stop()
	c := g.Client()
	c.SetPrefix(base)

	r, err := c.Post(ctx, "/cart/items", `{"skuId":"A1","qty":2}`)
	if err != nil {
		t.Fatalf("POST 失败: %v", err)
	}
	defer r.Close()
	var env envelope
	if err = json.Unmarshal(r.ReadAll(), &env); err != nil {
		t.Fatalf("响应解析失败: %v (%s)", err, r.ReadAllString())
	}
	if env.Code != 0 || r.StatusCode != 200 {
		t.Fatalf("应为 200/code0: http=%d env=%+v", r.StatusCode, env)
	}

	r2, _ := c.Post(ctx, "/cart/items", `{"skuId":"A2","qty":0}`)
	defer r2.Close()
	var env2 envelope
	_ = json.Unmarshal(r2.ReadAll(), &env2)
	if r2.StatusCode != 422 || env2.Code != 422 {
		t.Fatalf("非法数量应 422: http=%d env=%+v", r2.StatusCode, env2)
	}

	r3, _ := c.Get(ctx, "/cart")
	defer r3.Close()
	var env3 envelope
	_ = json.Unmarshal(r3.ReadAll(), &env3)
	if len(env3.Data) == 0 {
		t.Fatalf("列表应有数据: %s", r3.ReadAllString())
	}
}
