package service

import (
 "os"
 "path/filepath"
 "testing"
)

func TestPurgeLegacyInsightHistory(t *testing.T){
 dir:=t.TempDir()
 hist:=filepath.Join(dir,"insight-history")
 if err:=os.MkdirAll(hist,0700);err!=nil{t.Fatal(err)}
 if err:=os.WriteFile(filepath.Join(hist,"legacy.json"),[]byte("private summary"),0600);err!=nil{t.Fatal(err)}
 other:=filepath.Join(dir,"project-data.json")
 if err:=os.WriteFile(other,[]byte("{}"),0600);err!=nil{t.Fatal(err)}
 if err:=PurgeLegacyInsightHistory(dir);err!=nil{t.Fatal(err)}
 if _,err:=os.Stat(hist);!os.IsNotExist(err){t.Errorf("legacy analysis archive was not removed: %v",err)}
 if _,err:=os.Stat(other);err!=nil{t.Fatalf("unrelated project data changed: %v",err)}
 if err:=PurgeLegacyInsightHistory("");err==nil{t.Fatal("empty data directory must be rejected")}
}
