package storage

import (
 "testing"
 "ibpc-workbench/model"
)

func TestInsightGrantsAreDeepCloned(t *testing.T){
 original:=&model.Project{ID:"p",Name:"Test",MemberIDs:[]string{"one"},InsightMemberIDs:[]string{"one"}}
 copy:=cloneProject(original)
 copy.InsightMemberIDs[0]="two"
 if original.InsightMemberIDs[0]!="one"{t.Fatal("insight grants exposed through aliasing")}
 copy.MemberIDs[0]="two"
 if original.MemberIDs[0]!="one"{t.Fatal("project members exposed through aliasing")}
}

func TestInsightGrantsPersist(t *testing.T){
 dir:=t.TempDir()
 store:=NewProjectStore(dir)
 p:=store.GetProject("default")
 p.InsightMemberIDs=[]string{"authorized"}
 if err:=store.SaveProject(p);err!=nil{t.Fatal(err)}
 reloaded:=NewProjectStore(dir)
 got:=reloaded.GetProject("default")
 if got==nil||len(got.InsightMemberIDs)!=1||got.InsightMemberIDs[0]!="authorized"{
  t.Fatalf("insight grants not persisted: %+v",got)
 }
}
