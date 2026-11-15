package service

import (
 "errors"
 "fmt"
 "net/http"
 "net/http/httptest"
 "strings"
 "sync/atomic"
 "testing"
 "time"

 "ibpc-workbench/model"
)

func TestViewerScopeSoftExpiryDegradedCacheAndAdminAlert(t *testing.T) {
 var mode atomic.Int32 // 0 success, 1 transient 503, 2 revoked 403
 var calls atomic.Int32
 remote:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
   w.Header().Set("Content-Type","application/json")
   if strings.HasSuffix(r.URL.Path,"/tables"){
      fmt.Fprint(w,`{"code":0,"data":{"items":[]}}`)
      return
   }
   calls.Add(1)
   switch mode.Load(){
   case 1:
     w.WriteHeader(503);fmt.Fprint(w,`{"code":503,"msg":"unavailable"}`);return
   case 2:
     w.WriteHeader(403);fmt.Fprint(w,`{"code":1254302,"msg":"permission denied"}`);return
   }
   if strings.HasSuffix(r.URL.Path,"/fields"){
     fmt.Fprint(w,`{"code":0,"data":{"items":[{"field_name":"标题","type":1}]}}`)
   }else if strings.HasSuffix(r.URL.Path,"/records"){
     fmt.Fprint(w,`{"code":0,"data":{"items":[{"record_id":"recordA","fields":{"标题":"visible-to-A"}}]}}`)
   }else{w.WriteHeader(404)}
 }))
 defer remote.Close()
 svc,store,cfg:=newMockServiceWithCfg(t)
 cfg.Server.Mock=false
 cfg.Feishu.BaseURL=remote.URL
 def,err:=store.CreateListDef(model.ListDef{Name:"安全范围验证清单",AppToken:"baseX",TableID:"tblX",TitleField:"标题"})
 if err!=nil{t.Fatal(err)}
 openID:="ou_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
 if err:=svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{OpenID:openID,AccessToken:"token-A",ExpiresAt:time.Now().Add(time.Hour)});err!=nil{t.Fatal(err)}
 alert:=make(chan string,10)
 svc.viewerAlertFn=func(to,msg string)error{alert<-to+" "+msg;return nil}
 key:=viewerScopeKey{OpenID:openID,ListID:def.ID}
 get:=func()(*model.ListCache,error){return svc.ListDataForViewer(def.ID,openID,false,false)}
 mutateAge:=func(age time.Duration){
  t.Helper()
  svc.viewerMu.Lock()
  e,ok:=svc.viewerScopes[key]
  if !ok{svc.viewerMu.Unlock();t.Fatal("missing cache")}
  e.Until=time.Now().Add(-time.Second)
  e.NextAttempt=time.Now().Add(-time.Second)
  e.Cache.LastSyncedAt=time.Now().Add(-age)
  svc.viewerScopes[key]=e
  svc.viewerMu.Unlock()
 }
 waitRefresh:=func(){
  t.Helper()
  deadline:=time.Now().Add(3*time.Second)
  for {
   svc.viewerMu.Lock();busy:=svc.viewerLoads[key]!=nil;svc.viewerMu.Unlock()
   if !busy{return}
   if time.Now().After(deadline){t.Fatal("background refresh did not finish")}
   time.Sleep(5*time.Millisecond)
  }
 }
 initial,err:=get()
 if err!=nil||len(initial.Records)!=1{t.Fatalf("initial verification: %+v %v",initial,err)}
 if initial.LastError!=""{t.Fatal("fresh cache should not be degraded")}
 // After 2m, the old cached view is returned immediately.
 mode.Store(1)
 mutateAge(3*time.Minute)
 stale,err:=get()
 if err!=nil||len(stale.Records)!=1{t.Fatalf("soft-expired cache blocked: %+v %v",stale,err)}
 waitRefresh()
 select{case <-alert:t.Fatal("alert sent before 30-minute threshold");default:}
 // After 30m, transient permission-check failure still serves the last
 // PERSONALLY verified data and notifies system/project admins.
 mutateAge(31*time.Minute)
 old,err:=get()
 if err!=nil||len(old.Records)!=1||!strings.Contains(old.LastError,"30分钟"){
  t.Fatalf("hard-expired cache unavailable: %+v %v",old,err)
 }
 waitRefresh()
 select{
 case msg:=<-alert:
  if !strings.Contains(msg,model.SeedAdminOpenID)||!strings.Contains(msg,"安全范围验证清单")||
     !strings.Contains(msg,"31 分钟") {t.Fatalf("bad Feishu alert: %s",msg)}
 case <-time.After(3*time.Second):t.Fatal("missing administrator Feishu alert")
 }
 before:=calls.Load()
 again,err:=get()
 if err!=nil||len(again.Records)!=1||calls.Load()!=before{
  t.Fatalf("stale-cache retry cooldown not respected: %+v %v",again,err)
 }
 select{case <-alert:t.Fatal("duplicate alert during cooldown");default:}
 // If the remote explicitly removes access, the next check purges stale cache.
 mode.Store(2)
 mutateAge(32*time.Minute)
 _,err=get()
 if err!=nil{t.Fatalf("previously verified cache should remain available during background check: %v",err)}
 waitRefresh()
 if _,err=get();!errors.Is(err,ErrViewerDataUnavailable){
  t.Fatalf("confirmed Feishu denial must invalidate stale cache: %v",err)
 }
 svc.viewerMu.Lock();_,stillCached:=svc.viewerScopes[key];svc.viewerMu.Unlock()
 if stillCached{t.Fatal("revoked scope cache must be deleted")}
}
