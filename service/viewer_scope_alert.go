package service

import (
 "encoding/json"
 "fmt"
 "log"
 "slices"
 "strings"
 "time"

 "ibpc-workbench/model"
)

// sendViewerScopeAlert notifies all configured system administrators and this
// project's administrators via Feishu robot DM. The message never includes
// source record values, raw token strings or the raw Feishu error response.
// Sending must not hold either viewerMu or actorMu.
func (s *WorkbenchService) sendViewerScopeAlert(userOpenID,listID string,age time.Duration) {
 s.sendViewerScopeAlertWithReason(userOpenID,listID,age,"")
}

func (s *WorkbenchService) sendViewerScopeAlertWithReason(userOpenID,listID string,age time.Duration,reason string) {
 pID:=s.projectID
 if pID=="" {pID="default"}
 p:=s.GetProject(pID)
 projectName:=pID
 if p!=nil && strings.TrimSpace(p.Name)!="" {projectName=p.Name}
 listName:=listID
 if def:=s.GetListDef(listID);def!=nil&&def.Name!="" {listName=def.Name}
 ageMins:=int(age.Minutes())
 if ageMins<30 {ageMins=30}
 memberLabel:=userOpenID
 recipients:=map[string]bool{}
 for _,u:=range s.ListWorkbenchUsers(){
  if u==nil||u.OpenID=="" {continue}
  if u.OpenID==userOpenID && strings.TrimSpace(u.Name)!="" {
   memberLabel=fmt.Sprintf("%s（%s）",strings.TrimSpace(u.Name),userOpenID)
  }
  if u.Role==model.RoleAdmin || (p!=nil&&slices.Contains(p.AdminIDs,u.OpenID)){
   recipients[u.OpenID]=true
  }
 }
 reasonLine:=""
 if r:=strings.TrimSpace(reason);r!=""{
  reasonLine=fmt.Sprintf("失败原因：%s\n",r)
 }
 msg:=fmt.Sprintf("【iBPC 数据权限校验异常】\n项目：%s\n清单：%s\n受影响成员：%s\n飞书权限上次成功验证：约 %d 分钟前\n%s当前状态：实时校验尚未成功。系统按既定容错策略继续只读提供该成员此前本人授权的缓存，可能不包含最新权限变更。\n请管理员核查飞书应用、用户授权及数据表高级权限；如果已经撤销该成员的权限，请立即取消其 iBPC 项目访问权或采取紧急隔离措施。",
  projectName,listName,memberLabel,ageMins,reasonLine)
 if len(recipients)==0 {
  log.Printf("⚠️ [viewer-scope] no administrator recipient for project=%s list=%s",pID,listID)
  return
 }
 for id:=range recipients{
  if err:=s.sendViewerScopeMessage(id,msg);err!=nil{
   // No raw responses or auth values in logs.
   log.Printf("⚠️ [viewer-scope] administrator Feishu alert could not be delivered: project=%s list=%s recipient=%s",pID,listID,id)
  }
 }
}

func (s *WorkbenchService) sendViewerScopeMessage(openID,message string)error{
 if s.viewerAlertFn!=nil{return s.viewerAlertFn(openID,message)}
 if s.cfg.Snapshot().Server.Mock{return nil}
 if s.client==nil{return fmt.Errorf("Feishu client unavailable")}
 body,_:=json.Marshal(map[string]string{"text":message})
 payload:=map[string]string{
  "receive_id":openID,
  "msg_type":"text",
  "content":string(body),
 }
 raw,err:=s.client.DoTenantRequest("POST","/open-apis/im/v1/messages?receive_id_type=open_id",payload)
 if err!=nil{return fmt.Errorf("Feishu admin message failed")}
 var result struct{ Code int `json:"code"`; Msg string `json:"msg"` }
 if err:=json.Unmarshal(raw,&result);err!=nil{return fmt.Errorf("unreadable Feishu message response")}
 if result.Code!=0{return fmt.Errorf("Feishu robot message rejected")}
 return nil
}
