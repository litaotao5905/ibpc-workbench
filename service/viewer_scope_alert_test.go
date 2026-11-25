package service

import (
 "encoding/json"
 "fmt"
 "net/http"
 "net/http/httptest"
 "strings"
 "sync/atomic"
 "testing"
 "time"

 "ibpc-workbench/model"
)

func TestViewerScopeAlertUsesFeishuBotDMToAdministrators(t *testing.T){
 var messages atomic.Int32
 remote:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  w.Header().Set("Content-Type","application/json")
  switch r.URL.Path{
  case "/open-apis/auth/v3/tenant_access_token/internal":
    fmt.Fprint(w,`{"code":0,"tenant_access_token":"t-test-bot","expire":7200}`)
  case "/open-apis/im/v1/messages":
    if r.URL.Query().Get("receive_id_type")!="open_id"||r.Header.Get("Authorization")!="Bearer t-test-bot"{
      t.Errorf("bot DM credentials: %s",r.Header.Get("Authorization"))
    }
    var payload struct{ ReceiveID string `json:"receive_id"`;MsgType string `json:"msg_type"`;Content string `json:"content"` }
    if err:=json.NewDecoder(r.Body).Decode(&payload);err!=nil{t.Error(err)}
    if payload.ReceiveID!=model.SeedAdminOpenID||payload.MsgType!="text"{t.Errorf("wrong administrator destination: %+v",payload)}
    var body struct{Text string `json:"text"`}
    if err:=json.Unmarshal([]byte(payload.Content),&body);err!=nil{t.Fatal(err)}
    if !strings.Contains(body.Text,"31 分钟")||!strings.Contains(body.Text,"权限校验异常"){t.Errorf("bad alert text: %s",body.Text)}
    messages.Add(1)
    fmt.Fprint(w,`{"code":0,"data":{"message_id":"om_scope_alert_test"}}`)
  default:
    t.Errorf("unexpected bot request %s",r.URL.Path)
    w.WriteHeader(http.StatusNotFound)
  }
 }))
 defer remote.Close()
 svc,store,cfg:=newMockServiceWithCfg(t)
 cfg.Server.Mock=false
 cfg.Feishu.BaseURL=remote.URL
 cfg.Feishu.AppID="cli_test"
 cfg.Feishu.AppSecret="test-secret"
 def,err:=store.CreateListDef(model.ListDef{Name:"测试权限告警",AppToken:"base_test",TableID:"tbl_test"})
 if err!=nil{t.Fatal(err)}
 svc.sendViewerScopeAlert("ou_nonadmin_test",def.ID,31*time.Minute)
 if messages.Load()!=1{t.Fatalf("want one system-admin DM, got %d",messages.Load())}
}

func TestViewerScopeAlertIncludesMemberNameAndSanitizedReason(t *testing.T){
 svc,store,cfg:=newMockServiceWithCfg(t)
 cfg.Server.Mock=false
 targetOpenID:="ou_named_member_1"
 if _,err:=svc.UpsertWorkbenchUser(targetOpenID,"宋雅娟",model.RoleMember);err!=nil{t.Fatal(err)}
 def,err:=store.CreateListDef(model.ListDef{Name:"问题清单",AppToken:"base_test",TableID:"tbl_test"})
 if err!=nil{t.Fatal(err)}
 var sent string
 svc.viewerAlertFn=func(to,msg string)error{
  sent=msg
  return nil
 }
 svc.sendViewerScopeAlertWithReason(targetOpenID,def.ID,45*time.Minute,"飞书数据计算未就绪 (1254607)")
 if !strings.Contains(sent,"宋雅娟（"+targetOpenID+"）"){
  t.Fatalf("expected member name + open_id in alert, got:\n%s",sent)
 }
 if !strings.Contains(sent,"失败原因：飞书数据计算未就绪 (1254607)"){
  t.Fatalf("expected sanitized reason in alert, got:\n%s",sent)
 }
}
