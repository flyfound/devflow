// Package logic —— 业务实现（init 注册到 service；并发保护用包级锁）
package logic

import (
	"context"
	"sync"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"

	"gfmini/internal/service"
)

type cCart struct {
	mu    sync.Mutex
	items map[string]int
}

func init() { service.RegisterCart(&cCart{items: make(map[string]int)}) }

func (c *cCart) Add(ctx context.Context, skuId string, qty int) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if qty < 1 {
		// gcode.New(数字码, "规格错误码", nil)
		return 0, gerror.NewCodef(gcode.New(422, "CART-001", nil), "数量必须为正")
	}
	c.items[skuId] += qty
	return len(c.items), nil
}

func (c *cCart) List(ctx context.Context) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.items))
	for sku := range c.items {
		out = append(out, sku)
	}
	return out, nil
}
