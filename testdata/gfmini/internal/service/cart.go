// Package service —— 业务接口定义（接口在 service，实现在 logic）
package service

import "context"

type ICart interface {
	Add(ctx context.Context, skuId string, qty int) (itemCount int, err error)
	List(ctx context.Context) (items []string, err error)
}

var localCart ICart

func RegisterCart(c ICart) { localCart = c }

func Cart() ICart {
	if localCart == nil {
		panic("service: logic 未注册")
	}
	return localCart
}
