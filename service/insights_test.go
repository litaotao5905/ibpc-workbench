package service

import (
 "os"
 "path/filepath"
 "strings"
 "testing"
 "time"
 "ibpc-workbench/model"
)

func TestInsightSensitiveFiltering(t *testing.T) {
 blocked:=[]string{"API Key","Git Token","SSH 密码","服务器地址","connection_notes","个人信息"}
 for _,name:=range blocked{
  if insightFieldAllowed(name){t.Errorf("sensitive field allowed: %q",name)}
 }
 for _,name:=range []string{"开发状态","负责人","截止日期","需求描述"}{
  if !insightFieldAllowed(name){t.Errorf("safe field blocked: %q",name)}
 }
 raw:="password: mypass\nGit Token: ghp_abcdefghijklmnopqrstuvwxyz1234"
 clean:=insightSafeText(raw,200)
 if strings.Contains(clean,"mypass")||strings.Contains(clean,"ghp_"){t.Fatalf("credential leakage: %s",clean)}
}

func TestInsightSessionStorageIsolation(t *testing.T) {
 dir:=t.TempDir()
 a,b:="ou_user_a","ou_user_b"
 p1,p2:=insightSessionPath(dir,a),insightSessionPath(dir,b)
 if p1==p2{t.Fatal("two users share history path")}
 if filepath.Dir(p1)!=filepath.Join(dir,"insight-history"){t.Fatal("unexpected history location")}
 empty,err:=readInsightSessions(p1);if err!=nil||len(empty)!=0{t.Fatalf("new store: %#v %v",empty,err)}
 s,err:=NewInsightSession("风险分析");if err!=nil{t.Fatal(err)}
 if !insightIDPattern.MatchString(s.ID){t.Fatalf("invalid ID: %s",s.ID)}
 s.Messages=[]model.InsightMessage{{Role:"user",Text:"分析任务",At:time.Now()}}
 if err:=writeInsightSessions(p1,[]model.InsightSession{s});err!=nil{t.Fatal(err)}
 stored,err:=readInsightSessions(p1)
 if err!=nil||len(stored)!=1||stored[0].ID!=s.ID{t.Fatalf("readback: %+v %v",stored,err)}
 other,err:=readInsightSessions(p2)
 if err!=nil||len(other)!=0{t.Fatalf("other user's history exposed: %+v %v",other,err)}
 fi,err:=os.Stat(p1);if err!=nil{t.Fatal(err)}
 if fi.Mode().Perm()&0077!=0{t.Fatalf("history file is readable by others: %v",fi.Mode())}
}
func TestInsightDateAndStatus(t *testing.T){
 if _,ok:=insightDate("不确定日期");ok{t.Fatal("accepted bad date")}
 if _,ok:=insightDate("2026-11-15");!ok{t.Fatal("rejected valid date")}
 if !insightCompleteStatus("已完成"){t.Fatal("completed status not detected")}
 if insightCompleteStatus("进行中"){t.Fatal("in progress incorrectly completed")}
}
