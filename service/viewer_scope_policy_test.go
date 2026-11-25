package service

import (
 "errors"
 "fmt"
 "net/http"
 "net/http/httptest"
 "strings"
 "sync"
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

func TestViewerScopeLargeTableSyncDelayProbeAvoidsFalseAlertAndUses500PageSize(t *testing.T) {
 var mode atomic.Int32 // 0=ok, 1=heavy view 1254607 but viewless probe ok, 2=probe 403
 var bgPageSizes []string
 var queryMu sync.Mutex
 remote:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  w.Header().Set("Content-Type","application/json")
  if strings.HasSuffix(r.URL.Path,"/tables"){
   fmt.Fprint(w,`{"code":0,"data":{"items":[{"table_id":"tblLarge","revision":99}]}}`)
   return
  }
  if strings.HasSuffix(r.URL.Path,"/fields"){
   if mode.Load()==2{
    w.WriteHeader(403);fmt.Fprint(w,`{"code":1254302,"msg":"permission denied"}`);return
   }
   fmt.Fprint(w,`{"code":0,"data":{"items":[{"field_name":"标题","type":1}]}}`)
   return
  }
  if strings.HasSuffix(r.URL.Path,"/records"){
   q:=r.URL.Query()
   viewID:=q.Get("view_id")
   pageSize:=q.Get("page_size")
   if viewID!=""{
    queryMu.Lock()
    bgPageSizes=append(bgPageSizes,pageSize)
    queryMu.Unlock()
   }
   if mode.Load()==1 && viewID!=""{
    w.WriteHeader(400);fmt.Fprint(w,`{"code":1254607,"msg":"Data not ready, please try again later"}`);return
   }
   if mode.Load()==2{
    w.WriteHeader(403);fmt.Fprint(w,`{"code":1254302,"msg":"permission denied"}`);return
   }
   fmt.Fprint(w,`{"code":0,"data":{"items":[{"record_id":"rec1","fields":{"标题":"ok"}}]}}`)
   return
  }
  w.WriteHeader(404)
 }))
 defer remote.Close()

 svc,store,cfg:=newMockServiceWithCfg(t)
 cfg.Server.Mock=false
 cfg.Feishu.BaseURL=remote.URL
 def,err:=store.CreateListDef(model.ListDef{Name:"九号问题清单",AppToken:"appLarge",TableID:"tblLarge",ViewID:"vew39Alpco",TitleField:"标题"})
 if err!=nil{t.Fatal(err)}
 openID:="ou_probe_member_1"
 if err:=svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{OpenID:openID,AccessToken:"tok-p1",ExpiresAt:time.Now().Add(time.Hour)});err!=nil{t.Fatal(err)}
 alerts:=make(chan string,5)
 svc.viewerAlertFn=func(to,msg string)error{alerts<-msg;return nil}
 key:=viewerScopeKey{OpenID:openID,ListID:def.ID}
 waitRefresh:=func(){
  t.Helper()
  deadline:=time.Now().Add(15*time.Second)
  for{
   svc.viewerMu.Lock();busy:=svc.viewerLoads[key]!=nil;svc.viewerMu.Unlock()
   if !busy{return}
   if time.Now().After(deadline){t.Fatal("background refresh timeout")}
   time.Sleep(5*time.Millisecond)
  }
 }

 // Initial load (no prevCache) uses page_size=200.
 initial,err:=svc.ListDataForViewer(def.ID,openID,false,false)
 if err!=nil||len(initial.Records)!=1{t.Fatalf("initial failed: %+v %v",initial,err)}

 // Subsequent background refresh with prevCache uses page_size=500; view_id query hits 1254607,
 // but viewless probe succeeds -> keep cache with mild sync_delayed hint and NO admin alert even >30m.
 mode.Store(1)
 svc.viewerMu.Lock()
 e:=svc.viewerScopes[key]
 e.Until=time.Now().Add(-time.Second)
 e.NextAttempt=time.Now().Add(-time.Second)
 e.Cache.LastSyncedAt=time.Now().Add(-35*time.Minute)
 e.Cache.Revision=50
 svc.viewerScopes[key]=e
 svc.viewerMu.Unlock()

 _,err=svc.ListDataForViewer(def.ID,openID,false,false)
 if err!=nil{t.Fatalf("should return cached view during background refresh: %v",err)}
 waitRefresh()

 delayed,err:=svc.ListDataForViewer(def.ID,openID,false,false)
 if err!=nil||len(delayed.Records)!=1{t.Fatalf("delayed cache missing: %+v %v",delayed,err)}
 if !strings.Contains(delayed.LastError,"大表同步延迟"){
  t.Fatalf("expected mild sync delay message, got %q",delayed.LastError)
 }
 select{
 case msg:=<-alerts:
  t.Fatalf("unexpected false-positive admin alert when lightweight probe succeeded: %s",msg)
 default:
 }
 queryMu.Lock()
 if len(bgPageSizes)<2||bgPageSizes[0]!="200"||bgPageSizes[1]!="500"{
  t.Fatalf("expected page sizes [200 500 ...], got %v",bgPageSizes)
 }
 queryMu.Unlock()

 // If lightweight probe later sees 403, cache must still be purged immediately.
 mode.Store(2)
 svc.viewerMu.Lock()
 e=svc.viewerScopes[key]
 e.Until=time.Now().Add(-time.Second)
 e.NextAttempt=time.Now().Add(-time.Second)
 svc.viewerScopes[key]=e
 svc.viewerMu.Unlock()
 _,_=svc.ListDataForViewer(def.ID,openID,false,false)
 waitRefresh()
 if _,err:=svc.ListDataForViewer(def.ID,openID,false,false);!errors.Is(err,ErrViewerDataUnavailable){
  t.Fatalf("revoked probe must purge cache immediately, got %v",err)
 }
}
