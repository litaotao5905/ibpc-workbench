package service

import (
	"errors"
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
	var items []ListItem
	devItems := 0
	for _, it := range svc.AllListItems() {
		if it.ListID == model.DevListID {
			devItems++
			continue
		}
		items = append(items, it)
	}
	if len(items) != 2 || items[1].Title != "需求二" || items[0].ListName != "需求" || devItems == 0 {
		t.Fatalf("候选条目不对（开发清单条目也应作为通用条目出现）: %+v dev=%d", items, devItems)
	}

	// 以通用清单方式选开发清单条目（list_id=dev）发起：并入开发项绑定
	byItem, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		SourceItems: []model.SourceItem{{ListID: model.DevListID, RecordID: "rec_demo_001"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(byItem.TaskIDs, []string{"task_001"}) { // mock 开发项 ID 非 task_bt_ 前缀，真实数据会镜像进 SourceItems
		t.Fatalf("按 dev 条目发起绑定不对: ids=%v items=%+v", byItem.TaskIDs, byItem.SourceItems)
	}

	// 开发清单条目与可配置清单条目混选：拒绝（问题45：不能跨清单发起会话）
	if _, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		TaskIDs:     []string{"task_001"},
		SourceItems: []model.SourceItem{{ListID: d.ID, RecordID: "rec2"}},
	}); !errors.Is(err, ErrCrossListItems) {
		t.Fatalf("混选开发清单与其他清单应报 ErrCrossListItems，实际: %v", err)
	}

	// 开发清单多选
	conv, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		TaskID:  "task_001",
		TaskIDs: []string{"task_001", "task_002"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(conv.TaskIDs, []string{"task_001", "task_002"}) || conv.TaskID != "task_001" || len(conv.SourceItems) != 0 {
		t.Fatalf("开发项多绑定不对: %+v", conv.TaskIDs)
	}
	if !strings.HasSuffix(conv.Title, "等2项") || len([]rune(conv.Title)) > 80 {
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

	// 同一可配置清单多选（含重复）
	convS, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		SourceItems: []model.SourceItem{{ListID: d.ID, RecordID: "rec1"}, {ListID: d.ID, RecordID: "rec2"}, {ListID: d.ID, RecordID: "rec2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(convS.SourceItems) != 2 || convS.SourceItems[1].Title != "需求二" || convS.HasBinding() {
		t.Fatalf("来源条目不对: %+v", convS.SourceItems)
	}
	if !strings.HasSuffix(convS.Title, "等2项") {
		t.Fatalf("默认标题不对: %q", convS.Title)
	}
	if got := store.GetConversationByID(convS.ID); got == nil || !got.HasSource(d.ID, "rec2") {
		t.Fatalf("落盘后应保留来源: %+v", got)
	}

	// 两个不同的可配置清单混选：拒绝
	d2, err := svc.CreateList(testAdmin, ListDefInput{Name: "问题", URL: "https://x.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb?table=tblQgr1L0PEBDs5p"})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitListSync(d2.ID, 5*time.Second)
	if _, _, err := svc.DispatchTask(testAdmin, model.DispatchTaskReq{
		SourceItems: []model.SourceItem{{ListID: d.ID, RecordID: "rec1"}, {ListID: d2.ID, RecordID: "rec1"}},
	}); !errors.Is(err, ErrCrossListItems) {
		t.Fatalf("两个清单混选应报 ErrCrossListItems，实际: %v", err)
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
