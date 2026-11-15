package api

import (
 "encoding/json"
 "net/http"
 "net/http/httptest"
 "testing"
 "strings"
)

func TestInsightDashboardRequiresLoginAndDisablesHistory(t *testing.T) {
 h,mux,cleanup:=setupTestServer(t)
 defer cleanup()
 h.assumeUser=nil
 noAuth:=httptest.NewRecorder()
 mux.ServeHTTP(noAuth,httptest.NewRequest(http.MethodGet,"/api/insights/dashboard",nil))
 if noAuth.Code!=http.StatusUnauthorized{t.Fatalf("unauthorized dashboard returned %d",noAuth.Code)}
 cookie:=mockAdminCookie(t,mux)
 request:=func(path string)*httptest.ResponseRecorder{
  req:=httptest.NewRequest(http.MethodGet,path,nil)
  req.AddCookie(cookie)
  w:=httptest.NewRecorder()
  mux.ServeHTTP(w,req)
  return w
 }
 w:=request("/api/insights/dashboard")
 if w.Code!=http.StatusOK{t.Fatalf("dashboard failed: %d %s",w.Code,w.Body.String())}
 if got:=w.Header().Get("Cache-Control");got!="private, no-store"{t.Errorf("dashboard cache header: %s",got)}
 var out struct{Code int `json:"code"`;Data struct{
   ProjectName string `json:"project_name"`
   Lists []struct{ID string `json:"id"`;Total int `json:"total"`} `json:"lists"`
 }}
 if err:=json.Unmarshal(w.Body.Bytes(),&out);err!=nil||out.Code!=0{t.Fatalf("invalid scoped dashboard: %v %s",err,w.Body.String())}
 if strings.Contains(w.Body.String(),`"sample_records"`) || strings.Contains(w.Body.String(),`"messages"`) {
  t.Fatal("dashboard summary must not expose record bodies or conversation messages")
 }
 for _,p:=range []string{"/api/insights/sessions","/api/insights/sessions/ins_0123456789abcdef01234567"}{
   result:=request(p)
   if result.Code!=http.StatusGone{t.Errorf("history endpoint %s still available (%d): %s",p,result.Code,result.Body.String())}
 }
}
