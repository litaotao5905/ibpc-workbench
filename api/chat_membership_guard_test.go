package api

import (
 "net/http"
 "net/http/httptest"
 "strings"
 "testing"

 "ibpc-workbench/service"
)

func TestFeishuChatMembershipProtectsListsMessagesAndFiles(t *testing.T){
 h,mux,cleanup:=setupTestServer(t);defer cleanup()
 h.checkChatMember=func(string,string)error{return service.ErrNotChatMember}
 for _,path:=range []string{
  "/api/conversations",
  "/api/conversations/conv_test/messages",
  "/api/conversations/conv_test/files",
  "/api/conversations/conv_test/messages/om_test/resources/key?type=image",
  "/api/conversation-pins",
 } {
  w:=httptest.NewRecorder()
  mux.ServeHTTP(w,httptest.NewRequest(http.MethodGet,path,nil))
  if w.Code!=http.StatusForbidden{t.Errorf("nonmember GET %s was not denied: %d %s",path,w.Code,w.Body.String())}
 }
 h.checkChatMember=func(string,string)error{return service.ErrChatMembershipUnverified}
 w:=httptest.NewRecorder()
 mux.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/api/conversations",nil))
 if w.Code!=http.StatusServiceUnavailable{t.Errorf("unverified group membership should not expose cached threads: %d",w.Code)}
 h.checkChatMember=func(string,string)error{return service.ErrChatMembershipNeedsAuth}
 w=httptest.NewRecorder()
 mux.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/api/conversations",nil))
 if w.Code!=http.StatusUnauthorized||!strings.Contains(w.Body.String(),`"need_auth":true`){
  t.Errorf("missing Feishu user authorization should be actionable 401: %d %s",w.Code,w.Body.String())
 }
 h.checkChatMember=func(string,string)error{return service.ErrChatMembershipAppScope}
 w=httptest.NewRecorder()
 mux.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/api/conversations",nil))
 if w.Code!=http.StatusServiceUnavailable||!strings.Contains(w.Body.String(),"应用"){
  t.Errorf("application scope not distinguished from nonmember: %d %s",w.Code,w.Body.String())
 }
 h.checkChatMember=func(string,string)error{return nil}
 w=httptest.NewRecorder()
 mux.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/api/conversations",nil))
 if w.Code!=http.StatusOK{t.Errorf("authorized group member denied: %d %s",w.Code,w.Body.String())}
}
