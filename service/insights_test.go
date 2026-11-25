package service

import (
	"fmt"
	"ibpc-workbench/model"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuildInsightDatasetForViewerFetchesConcurrentlyInDisplayOrder(t *testing.T) {
	arrived := make(chan string, 2)
	gates := map[string]chan struct{}{"tblEarly": make(chan struct{}), "tblLate": make(chan struct{})}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/tables"):
			fmt.Fprint(w, `{"code":0,"data":{"items":[]}}`)
		case strings.HasSuffix(r.URL.Path, "/fields"):
			fmt.Fprint(w, `{"code":0,"data":{"items":[{"field_name":"标题","type":1}]}}`)
		case strings.HasSuffix(r.URL.Path, "/records"):
			parts := strings.Split(r.URL.Path, "/")
			table := parts[len(parts)-2]
			if gate, ok := gates[table]; ok {
				arrived <- table
				<-gate
				fmt.Fprintf(w, `{"code":0,"data":{"items":[{"record_id":%q,"fields":{"标题":%q}}]}}`, "rec"+table, table)
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()
	early, late := gates["tblEarly"], gates["tblLate"]
	releaseEarly := sync.OnceFunc(func() { close(early) })
	defer releaseEarly()
	releaseLate := sync.OnceFunc(func() { close(late) })
	defer releaseLate()

	svc, store, cfg := newMockServiceWithCfg(t)
	cfg.Server.Mock = false
	cfg.Feishu.BaseURL = remote.URL
	if err := store.DeleteListDef(model.DevListID); err != nil {
		t.Fatal(err)
	}
	lateDef, err := store.CreateListDef(model.ListDef{Name: "第二张", AppToken: "baseX", TableID: "tblLate", Order: 20})
	if err != nil {
		t.Fatal(err)
	}
	earlyDef, err := store.CreateListDef(model.ListDef{Name: "第一张", AppToken: "baseX", TableID: "tblEarly", Order: 10})
	if err != nil {
		t.Fatal(err)
	}
	openID := "ou_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{OpenID: openID, AccessToken: "token-A", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	type buildResult struct {
		dataset InsightDataset
		err     error
	}
	done := make(chan buildResult, 1)
	go func() {
		dataset, err := svc.BuildInsightDatasetForViewer(openID, false)
		done <- buildResult{dataset, err}
	}()
	deadline := time.After(3 * time.Second)
	var started []string
	for range 2 {
		select {
		case table := <-arrived:
			started = append(started, table)
		case <-deadline:
			t.Fatalf("both Feishu tables should be requested before either is released, got %v", started)
		}
	}
	slices.Sort(started)
	if !slices.Equal(started, []string{"tblEarly", "tblLate"}) {
		t.Fatalf("unexpected table requests: %v", started)
	}
	releaseLate()
	// Wait for the later list to complete while the first list is still blocked.
	if cache, err := svc.ListDataForViewer(lateDef.ID, openID, false, false); err != nil || len(cache.Records) != 1 {
		t.Fatalf("later list did not finish first: %v, %v", cache, err)
	}
	releaseEarly()
	got := <-done
	if got.err != nil {
		t.Fatal(got.err)
	}
	if len(got.dataset.Lists) != 2 || got.dataset.Lists[0].ID != earlyDef.ID || got.dataset.Lists[1].ID != lateDef.ID ||
		got.dataset.Lists[0].Total != 1 || got.dataset.Lists[1].Total != 1 {
		t.Fatalf("lists are not in display order: %+v", got.dataset.Lists)
	}
	ev := got.dataset.Evidence
	if len(ev) != 4 || ev[0].ListID != earlyDef.ID || ev[1].ListID != earlyDef.ID || ev[2].ListID != lateDef.ID || ev[3].ListID != lateDef.ID {
		t.Fatalf("evidence is not in display order: %+v", ev)
	}
}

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
func TestBuildInsightTemplateDatasetRecordIDAndHighCap(t *testing.T) {
	svc, store, _ := newMockServiceWithCfg(t)
	if err := store.DeleteListDef(model.DevListID); err != nil {
		t.Fatal(err)
	}
	list, err := store.CreateListDef(model.ListDef{Name: "大批量清单", AppToken: "baseBulk", TableID: "tblBulk"})
	if err != nil {
		t.Fatal(err)
	}
	fields := []model.ListField{{Name: "标题", Type: 1}, {Name: "状态", Type: 1}}
	records := make([]model.ListRecord, 0, 200)
	for i := 0; i < 200; i++ {
		records = append(records, model.ListRecord{
			RecordID: fmt.Sprintf("rec_bulk_%03d", i),
			Fields:   map[string]string{"标题": fmt.Sprintf("项 %d", i), "状态": "进行中", "密钥字段": "SECRET"},
		})
	}
	if err := store.SaveListData(list.ID, fields, records, time.Now()); err != nil {
		t.Fatal(err)
	}
	openID := "ou_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := svc.accountStore.SaveUserAuth(&model.FeishuUserAuth{OpenID: openID, AccessToken: "token-A", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	llmDS, err := svc.BuildInsightDatasetForViewer(openID, false)
	if err != nil {
		t.Fatal(err)
	}
	tplDS, err := svc.BuildInsightTemplateDatasetForViewer(openID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(llmDS.Lists) != 1 || len(tplDS.Lists) != 1 {
		t.Fatalf("unexpected list count: llm=%d tpl=%d", len(llmDS.Lists), len(tplDS.Lists))
	}
	if len(llmDS.Lists[0].Records) != insightMaxRecordsPerList {
		t.Fatalf("LLM dataset should cap at %d, got %d", insightMaxRecordsPerList, len(llmDS.Lists[0].Records))
	}
	if len(tplDS.Lists[0].Records) != 200 {
		t.Fatalf("template dataset should include all 200 records, got %d", len(tplDS.Lists[0].Records))
	}
	if tplDS.Lists[0].Records[0].RecordID == "" || tplDS.Lists[0].Records[0].RecordID != "rec_bulk_000" {
		t.Fatalf("missing record_id on template sample: %+v", tplDS.Lists[0].Records[0])
	}
	for _, rec := range tplDS.Lists[0].Records {
		if _, ok := rec.Fields["密钥字段"]; ok {
			t.Fatalf("sensitive field leaked into template dataset: %+v", rec.Fields)
		}
	}
}

func TestInsightDateAndStatus(t *testing.T){
 if _,ok:=insightDate("不确定日期");ok{t.Fatal("accepted bad date")}
 if _,ok:=insightDate("2026-11-15");!ok{t.Fatal("rejected valid date")}
 if !insightCompleteStatus("已完成"){t.Fatal("completed status not detected")}
 if insightCompleteStatus("进行中"){t.Fatal("in progress incorrectly completed")}
}
