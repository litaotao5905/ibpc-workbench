package api

import (
 "errors"
 "net/http"

 "ibpc-workbench/service"
)

// Never include raw Feishu API error bodies or OAuth credentials in client responses.
func (h *Handler) viewerScopeError(w http.ResponseWriter, err error) {
 switch {
 case errors.Is(err,service.ErrListNotFound):
  h.error(w,http.StatusNotFound,"清单不存在")
 case errors.Is(err,service.ErrViewerAuthRequired):
  h.json(w,http.StatusUnauthorized,map[string]any{
    "code":codeNeedAuth,"need_auth":true,
    "msg":"请先以本人飞书身份授权，然后重试读取清单",
  })
 default:
  h.error(w,http.StatusForbidden,"无法验证当前用户在飞书中的数据访问范围，已拒绝展示缓存；请检查飞书权限或重新授权")
 }
}
