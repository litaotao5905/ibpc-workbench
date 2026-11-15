package feishu

import (
 "net/http"
 "net/http/httptest"
 "testing"
)

func TestGroupMembershipUsesUserTokenNotBot(t *testing.T) {
 seen:=0
 mux:=http.NewServeMux()
 mux.HandleFunc("/open-apis/im/v1/chats/oc_abcdefghijklmnopqrstuvwxyz012345/members/is_in_chat",func(w http.ResponseWriter,r *http.Request){
  if r.Method!="GET"{t.Errorf("unexpected method %s",r.Method)}
  if r.Header.Get("Authorization")==""{t.Error("missing personal token")}
  seen++
  writeJSON(w,200,map[string]any{"code":0,"data":map[string]any{"is_in_chat":false}})
 })
 server:=httptest.NewServer(mux);defer server.Close()
 cfg:=newTestConfig(server.URL)
 svc:=NewIMService(newUserAuthedClient(cfg),cfg)
 member,err:=svc.IsInChat("oc_abcdefghijklmnopqrstuvwxyz012345")
 if err!=nil||member||seen!=1{t.Fatalf("nonmember incorrectly admitted: member=%v err=%v calls=%d",member,err,seen)}
 if _,err=svc.IsInChat("bad");err==nil{t.Fatal("invalid group ID accepted")}
}
