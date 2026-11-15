package api

import (
 "testing"
 "ibpc-workbench/model"
 "ibpc-workbench/service"
)

func TestInsightGrantSeparation(t *testing.T){
 p:=&model.Project{ID:"p1",MemberIDs:[]string{"ordinary","granted"},AdminIDs:[]string{"project_admin"},InsightMemberIDs:[]string{"granted"}}
 cases:=[]struct{name string;u *model.WorkbenchUser;want bool}{
  {"normal member",&model.WorkbenchUser{OpenID:"ordinary",Role:model.RoleMember},false},
  {"granted member",&model.WorkbenchUser{OpenID:"granted",Role:model.RoleMember},true},
  {"project admin",&model.WorkbenchUser{OpenID:"project_admin",Role:model.RoleMember},true},
  {"system admin",&model.WorkbenchUser{OpenID:"global",Role:model.RoleAdmin},true},
  {"non-member",&model.WorkbenchUser{OpenID:"unrelated",Role:model.RoleMember},false},
 }
 for _,c:=range cases{if got:=insightAllowed(p,c.u);got!=c.want{t.Errorf("%s: got %v want %v",c.name,got,c.want)}}
 if insightAllowed(nil,cases[0].u){t.Fatal("nil project should not grant access")}
 if service.CanAccessProject(p,cases[4].u){t.Fatal("project permission mismatch")}
}
func TestInsightEvidenceCannotBeInvented(t *testing.T){
 src:=map[string]model.InsightEvidence{
  "r:dev:record1":{ID:"r:dev:record1",Kind:"record",Title:"需求 A",ListID:"dev",RecordID:"record1"},
 }
 raw:=`{"title":"风险分析","summary":"发现一个需要检查的问题","cards":[{"kind":"list","title":"风险","items":["可能延期"],"evidence_ids":["r:dev:record1","r:other:secret"]}]}`
 ans,err:=insightParseAnswer(raw,src);if err!=nil{t.Fatal(err)}
 if len(ans.Evidence)!=1||len(ans.Cards[0].EvidenceIDs)!=1{t.Fatalf("unverified source survived: %+v",ans)}
 if ans.Evidence[0].RecordID!="record1"{t.Fatalf("wrong source: %+v",ans.Evidence[0])}
}
func TestInsightToolSearchLimitedToProvidedSnapshot(t *testing.T){
 ds:=service.InsightDataset{ProjectID:"p1",Lists:[]service.InsightListSnapshot{
  {ID:"dev",Records:[]service.InsightRecord{{EvidenceID:"r:dev:1",Title:"任务一",Fields:map[string]string{"状态":"进行中"}}}},
 }}
 result,ids:=insightToolResult(nil,ds,true,"search_records",`{"query":"任务","list_id":"other","limit":1000}`)
 if len(ids)!=0{t.Fatalf("cross-list records: %+v",result)}
 _,ids=insightToolResult(nil,ds,true,"search_records",`{"query":"任务","list_id":"dev"}`)
 if len(ids)!=1||ids[0]!="r:dev:1"{t.Fatalf("search results: %+v",ids)}
}
