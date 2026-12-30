// Package controller —— 薄控制器（只委托，不含业务）
package controller

import (
	"context"

	"gfmini/api"
	"gfmini/internal/service"
)

type Cart struct{}

func (c *Cart) Add(ctx context.Context, req *api.ReqAdd) (res *api.ResAdd, err error) {
	n, err := service.Cart().Add(ctx, req.SkuId, req.Qty)
	if err != nil {
		return nil, err
	}
	return &api.ResAdd{ItemCount: n}, nil
}

func (c *Cart) List(ctx context.Context, req *api.ReqList) (res *api.ResList, err error) {
	items, err := service.Cart().List(ctx)
	if err != nil {
		return nil, err
	}
	return &api.ResList{Items: items}, nil
}
