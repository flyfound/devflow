// gfprobe —— GoFrame v2 标准装配（main.go 只做装配）
package main

import (
	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"

	"gfmini/internal/controller"
	_ "gfmini/internal/logic"
	"gfmini/internal/middleware"
)

func main() {
	s := g.Server()
	s.Group("/", func(group *ghttp.RouterGroup) {
		group.Middleware(middleware.Response)
		group.Bind(controller.Cart{})
	})
	s.SetPort(8199)
	s.Run()
}
