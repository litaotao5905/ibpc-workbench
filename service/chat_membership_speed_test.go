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

// A synthetic Feishu group API verifies both the result and the hot-path
// behavior; it is not a substitute for testing the real tenant OAuth scope.
func TestChatMembershipUsesUserTokenWithoutBlockingSharedSync(t *testing.T) {
 var calls atomic.Int32
 var mode atomic.Int32 // 0 member, 1 nonmember, 2 missing app scope
 srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
   if !strings.HasSuffix(r.URL.Path,"/members/is_in_chat"){http.NotFound(w,r);return}
   if r.Header.Get("Authorization")!="Bearer token-actor-A"{
     t.Errorf("membership did not use the current user's token")
     w.WriteHeader(401);fmt.Fprint(w,`{"code":99991668,"msg":"bad token"}`);return
   }
   calls.Add(1);w.Header().Set("Content-Type","application/json")
   switch mode.Load(){
   case 1:fmt.Fprint(w,`{"code":0,"data":{"is_in_chat":false}}`)
   case 2:w.WriteHeader(403);fmt.Fprint(w,`{"code":99991672,"msg":"missing scope"}`)
   default:fmt.Fprint(w,`{"code":0,"data":{"is_in_chat":true}}`)
   }
 }))
 defer srv.Close()
 svc,_,cfg:=newMockServiceWithCfg(t)
 cfg.Server.Mock=false
 cfg.Feishu.BaseURL=srv.URL
 openID:="ou_member_group_actor_A"
 chatID:="oc_abcdefghijklmnopqrstuvwxyz012345"
 if err:=svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{
  OpenID:openID,AccessToken:"token-actor-A",ExpiresAt:time.Now().Add(time.Hour),
  AuthorizedAt:time.Now(),
 });err!=nil{t.Fatal(err)}
 // Locking actorMu simulates a long background Bitable synchronization.
 // A valid explicit personal token must allow membership checks concurrently.
 svc.actorMu.Lock()
 result:=make(chan error,1)
 go func(){result<-svc.RequireChatMember(openID,chatID)}()
 select{
 case err:=<-result:
  if err!=nil{t.Fatalf("authorized Feishu user denied: %v",err)}
 case <-time.After(2*time.Second):
  svc.actorMu.Unlock()
  t.Fatal("group membership blocked by unrelated Bitable sync actor lock")
 }
 svc.actorMu.Unlock()
 if err:=svc.RequireChatMember(openID,chatID);err!=nil{t.Fatal(err)}
 if calls.Load()!=1{t.Fatalf("cached group membership should not refetch, calls=%d",calls.Load())}
 svc.chatMembers.Lock()
 delete(svc.chatMembers.entries,chatMemberKey{OpenID:openID,ChatID:chatID})
 svc.chatMembers.Unlock()
 mode.Store(1)
 if err:=svc.RequireChatMember(openID,chatID);!errors.Is(err,ErrNotChatMember){
  t.Fatalf("explicit nonmember was not denied: %v",err)
 }
 svc.chatMembers.Lock()
 delete(svc.chatMembers.entries,chatMemberKey{OpenID:openID,ChatID:chatID})
 svc.chatMembers.Unlock()
 mode.Store(2)
 if err:=svc.RequireChatMember(openID,chatID);!errors.Is(err,ErrChatMembershipAppScope){
  t.Fatalf("missing app scope should not be misclassified as nonmember: %v",err)
 }
 if err:=svc.RequireChatMember("ou_unknown_user",chatID);!errors.Is(err,ErrChatMembershipNeedsAuth){
  t.Fatalf("missing personal OAuth should return actionable auth error: %v",err)
 }
}

func TestChatMembershipSingleflightOnConcurrentColdCalls(t *testing.T){
 var calls atomic.Int32
 release:=make(chan struct{})
 srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
   calls.Add(1)
   <-release
   w.Header().Set("Content-Type","application/json")
   fmt.Fprint(w,`{"code":0,"data":{"is_in_chat":true}}`)
 }))
 defer srv.Close()
 svc,_,cfg:=newMockServiceWithCfg(t)
 cfg.Server.Mock=false
 cfg.Feishu.BaseURL=srv.URL
 openID:="ou_member_group_singleflight"
 chatID:="oc_abcdefghijklmnopqrstuvwxyz012345"
 if err:=svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{
  OpenID:openID,AccessToken:"token-fast",ExpiresAt:time.Now().Add(time.Hour),
 });err!=nil{t.Fatal(err)}
 done:=make(chan error,8)
 for i:=0;i<8;i++{go func(){done<-svc.RequireChatMember(openID,chatID)}()}}
 // Give workers a chance to queue, then let Feishu respond.
 time.Sleep(35*time.Millisecond)
 close(release)
 for i:=0;i<8;i++{
   if err:=<-done;err!=nil{t.Fatalf("concurrent membership lookup failed: %v",err)}
 }
 if calls.Load()!=1{t.Fatalf("concurrent cold checks made %d external calls",calls.Load())}
}
