package feishu

import (
 "net/http"
 "net/http/httptest"
 "testing"
)

func TestWikiNodeCopyUsesUserIdentityAndPreservesOriginal(t *testing.T) {
 var copyCalls int
 mux:=http.NewServeMux()
 mux.HandleFunc("/open-apis/wiki/v2/spaces/get_node",func(w http.ResponseWriter,r *http.Request){
  if r.Header.Get("Authorization")==""{t.Error("missing user auth")}
  token:=r.URL.Query().Get("token")
  if r.URL.Query().Get("obj_type")!="wiki"{t.Error("missing wiki obj_type")}
  switch token{
  case "wikSOURCE0001":
    writeJSON(w,200,map[string]any{"code":0,"data":map[string]any{"node":map[string]any{
      "space_id":"123","node_token":token,"obj_token":"docxSOURCE01","obj_type":"docx","title":"源文档"}}})
  case "wikPARENT0002":
    writeJSON(w,200,map[string]any{"code":0,"data":map[string]any{"node":map[string]any{
      "space_id":"456","node_token":token,"obj_token":"docxPARENT01","obj_type":"docx","title":"目标目录"}}})
  default:
    writeJSON(w,404,map[string]any{"code":404,"msg":"not found"})
  }
 })
 mux.HandleFunc("/open-apis/wiki/v2/spaces/123/nodes/wikSOURCE0001/copy",func(w http.ResponseWriter,r *http.Request){
  if r.Method!="POST"{t.Errorf("method %s",r.Method)}
  body:=readBody(t,r)
  if body["target_space_id"]!="456"||body["target_parent_token"]!="wikPARENT0002"||
     body["title"]!="新副本"{t.Errorf("wrong copy request: %+v",body)}
  copyCalls++
  writeJSON(w,200,map[string]any{"code":0,"data":map[string]any{"node":map[string]any{
   "node_token":"wikCOPIED0003","title":"新副本"}}})
 })
 server:=httptest.NewServer(mux);defer server.Close()
 cfg:=newTestConfig(server.URL)
 svc:=NewIMService(newUserAuthedClient(cfg),cfg)
 name,link,err:=svc.CopyWikiNode("wikSOURCE0001","456","wikPARENT0002","新副本")
 if err!=nil||name!="新副本"||link!="https://www.feishu.cn/wiki/wikCOPIED0003"||copyCalls!=1{
  t.Fatalf("wiki copy failed: %q %q %v calls=%d",name,link,err,copyCalls)
 }
 if _,_,err:=svc.CopyWikiNode("wikSOURCE0001","incorrect","wikPARENT0002","");err==nil{
  t.Fatal("cross-space parent inconsistency was accepted")
 }
 if copyCalls!=1{t.Fatalf("unauthorized destination caused copy: %d",copyCalls)}
}
