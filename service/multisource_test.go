package service

import (
	"slices"
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestMultiItemTitle(t *testing.T) {
	if got := MultiItemTitle("短标题", 3); got != "短标题等3项" {
		t.Fatal(got)
	}
	got := MultiItemTitle(strings.Repeat("长", 90), 12)
	if len([]rune(got)) != 80 || !strings.HasSuffix(got, "等12项") {
		t.Fatal(got)
	}
}

func TestDispatchTask_MultiTasksAndSourceItems(t *testing.T) {
	svc, store := newMockService(t)
	svc.listFetchFn = func(def model.ListDef, openID string) ([]model.ListField, []model.ListRecord, error) {
		return []model.ListField{{Name: "标题", Type: 1}}, []model.ListRecord{{RecordID: "rec1", Fields: map[string]string{"标题": "需求一"}}, {RecordID: "rec2", Fields: map[string]string{"标题": "需求二"}}}, nil
	}
	d, err := svc.CreateList(testAdmin, ListDefInput{Name: "需求", URL: "https://x.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb?table=tblQgr1L0PEBDs5o"})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitListSync(d.ID, 5*time.Second)
	if items := svc.AllListItems(); len(items) != 2 || items[1].Title != "需求二" || items[0].ListName != "需求" {
		t.Fatalf("候选条目不对: %+v", items)
	}

	conv, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		TaskID:      "task_001",
		TaskIDs:     []string{"task_001", "task_002"},
		SourceItems: []model.SourceItem{{ListID: d.ID, RecordID: "rec2"}, {ListID: d.ID, RecordID: "rec2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(conv.TaskIDs, []string{"task_001", "task_002"}) || conv.TaskID != "task_001" {
		t.Fatalf("开发项多绑定不对: %+v", conv.TaskIDs)
	}
	if len(conv.SourceItems) != 1 || conv.SourceItems[0].Title != "需求二" {
		t.Fatalf("来源条目不对: %+v", conv.SourceItems)
	}
	if !strings.HasSuffix(conv.Title, "等3项") || len([]rune(conv.Title)) > 80 {
		t.Fatalf("默认标题不对: %q", conv.Title)
	}
	for _, tid := range []string{"task_001", "task_002"} {
		found := false
		for _, c := range svc.GetTaskConversations(tid) {
			found = found || c.ID == conv.ID
		}
		if !found {
			t.Fatalf("%s 应能看到该会话", tid)
		}
	}
	if got := store.GetConversationByID(conv.ID); got == nil || !got.HasSource(d.ID, "rec2") {
		t.Fatalf("落盘后应保留来源: %+v", got)
	}

	// 仅可配置清单条目（旧单来源字段）：不绑定开发项
	conv2, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{SourceListID: d.ID, SourceRecordID: "rec1", ConversationTitle: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if conv2.HasBinding() || len(conv2.SourceItems) != 1 || conv2.SourceItems[0].Title != "需求一" || conv2.SourceListID != "" {
		t.Fatalf("旧单来源应并入 SourceItems: %+v", conv2)
	}

	if _, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{SourceItems: []model.SourceItem{{ListID: "nope", RecordID: "r"}}, ConversationTitle: "x"}); err == nil {
		t.Fatal("不存在的清单应报错")
	}
	if _, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{TaskIDs: []string{"task_404"}, ConversationTitle: "x"}); err == nil {
		t.Fatal("不存在的开发项应报错")
	}
}
