package api

import (
 "errors"
 "net/http"
 "strings"
 "ibpc-workbench/model"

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
 case errors.Is(err,service.ErrViewerSyncBusy):
  h.error(w,http.StatusServiceUnavailable,"飞书数据量较大或暂未就绪，同步暂时超时；请稍候几秒刷新或点击右上角「手工同步」")
 default:
  h.error(w,http.StatusForbidden,"无法验证当前用户在飞书中的数据访问范围，已拒绝展示缓存；请检查飞书权限或重新授权")
 }
}


// handleFeishuScopeCheck is an on-demand, actor-only diagnostics endpoint.
// It reveals NO cell contents, credentials, or privileged cache records.
// Antigravity can compare two real users' visible IDs and field names to Feishu.
func (h *Handler) handleFeishuScopeCheck(w http.ResponseWriter,r *http.Request){
 if r.Method!=http.MethodGet{h.error(w,405,"Method not allowed");return}
 u:=userFrom(r)
 if u==nil{h.error(w,401,"未登录");return}
 listID:=strings.TrimSpace(r.URL.Query().Get("list_id"))
 if listID==""{listID=model.DevListID}
 c,err:=h.svc.ListDataForViewer(listID,u.OpenID,false,true)
 if err!=nil{h.viewerScopeError(w,err);return}
 fields:=make([]string,0,len(c.Fields))
 for _,f:=range c.Fields{fields=append(fields,f.Name)}
 ids:=make([]string,0,min(len(c.Records),100))
 for i,rec:=range c.Records{if i>=100{break};ids=append(ids,rec.RecordID)}
 w.Header().Set("Cache-Control","private, no-store")
 h.json(w,200,map[string]any{"code":0,"data":map[string]any{
    "list_id":listID,"visible_record_count":len(c.Records),
    "visible_field_names":fields,"sample_record_ids":ids,
    "sample_truncated":len(c.Records)>100,"checked_at":c.LastSyncedAt,
    "identity":"current_user_only","source":"feishu_user_access_token",
 }})
}
