// Package middleware —— 自定义响应中间件：按规格 HTTP 映射输出状态码
// 三类错误通道必须全覆盖：参数校验(gcode 51)、业务 gerror(gcode)、未知(500)
package middleware

import (
	"net/http"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"
)

func Response(r *ghttp.Request) {
	r.Middleware.Next()
	var (
		code       = 0
		msg        = "OK"
		data       = r.GetHandlerResponse()
		httpStatus = http.StatusOK
	)
	if err := r.GetError(); err != nil {
		gc := gerror.Code(err)
		code = gc.Code()
		if code == gcode.CodeValidationFailed.Code() {
			code = 422 // 对外统一规格错误码，gf 内部校验码(51)不外泄
		}
		msg = err.Error()
		httpStatus = httpStatusFromCode(err, gc)
	}
	r.Response.WriteStatus(httpStatus, g.Map{"code": code, "message": msg, "data": data})
}

// httpStatusFromCode 规格的 HTTP 映射：校验失败→422；业务码→对应状态；其余→500
func httpStatusFromCode(err error, c gcode.Code) int {
	if gerror.HasCode(err, gcode.CodeValidationFailed) || c.Code() == gcode.CodeValidationFailed.Code() {
		return http.StatusUnprocessableEntity
	}
	switch c.Code() {
	case 422, 40001:
		return http.StatusUnprocessableEntity
	case 401:
		return http.StatusUnauthorized
	case 404:
		return http.StatusNotFound
	case 409:
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
