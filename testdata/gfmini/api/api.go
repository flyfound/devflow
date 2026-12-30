// Package api —— 请求/响应 DTO 定义（GoFrame v2 标准结构）
package api

import "github.com/gogf/gf/v2/frame/g"

type ReqAdd struct {
	g.Meta `path:"/cart/items" method:"post" tags:"cart" summary:"加入购物车"`
	SkuId  string `json:"skuId" v:"required"`
	Qty    int    `json:"qty" v:"min:1"`
}
type ResAdd struct {
	ItemCount int `json:"itemCount"`
}

type ReqList struct {
	g.Meta `path:"/cart" method:"get" tags:"cart" summary:"查看购物车"`
}
type ResList struct {
	Items []string `json:"items"`
}
