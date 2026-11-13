package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

func setupTestServer(t *testing.T) (*Handler, *http.ServeMux, func()) {
	return newTestServer(t, nil)
}

// newTestServer 构造测试服务；auth 非空时预先写入存储，模拟已完成个人授权
func newTestServer(t *testing.T, auth *model.FeishuUserAuth) (*Handler, *http.ServeMux, func()) {
	tempDir, err := os.MkdirTemp("", "api_test_*")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}

	cfg := &config.AppConfig{
		Server: config.ServerConfig{
			Addr:    "127.0.0.1:8099",
			DataDir: tempDir,
			Mock:    true,
		},
		Feishu: config.FeishuConfig{
			AppID:       "cli_mock",
			GroupChatID: "oc_mock",
			MyUserName:  "李涛涛",
		},
		Bitable: config.BitableConfig{
			Enabled:      true,
			FieldMapping: config.FieldMapping{Status: "开发状态"},
		},
	}

	store, err := storage.NewStore(tempDir)
	if err != nil {
		t.Fatalf("初始化 Store 失败: %v", err)
	}
	if auth != nil {
		if err := store.SaveUserAuth(auth); err != nil {
			t.Fatalf("预置授权失败: %v", err)
		}
	}

	svc := service.NewWorkbenchService(cfg, store)
	handler := NewHandler(cfg, svc)
	grantTestAdmin(handler, auth)

	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	cleanup := func() {
		os.RemoveAll(tempDir)
	}

	return handler, mux, cleanup
}

// grantTestAdmin 让既有接口测试以管理员身份通过登录门。个人令牌带 open_id 时，会话身份与该令牌对齐。
func grantTestAdmin(h *Handler, auth *model.FeishuUserAuth) {
	principal := &model.WorkbenchUser{
		OpenID: model.SeedAdminOpenID,
		Name:   model.SeedAdminName,
		Role:   model.RoleAdmin,
	}
	if auth != nil && strings.TrimSpace(auth.OpenID) != "" {
		principal.OpenID = auth.OpenID
		if auth.Name != "" {
			principal.Name = auth.Name
		}
	}
	h.assumeUser = principal
}

func TestHealthCheck(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("期望状态码 200，实际 %d", w.Code)
	}

	var res map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&res); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	if res["status"] != "ok" {
		t.Errorf("期望 status=ok，实际 %v", res["status"])
	}
}

func TestTasksAPI_Flow(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	// 1. 获取任务列表
	req := httptest.NewRequest(http.MethodGet, "/api/tasks?only_mine=false", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("获取任务列表失败，状态码: %d", w.Code)
	}

	var taskListResp struct {
		Code int           `json:"code"`
		Data []*model.Task `json:"data"`
	}
	if err := json.NewDecoder(w.Body).Decode(&taskListResp); err != nil {
		t.Fatalf("解析任务列表失败: %v", err)
	}

	if len(taskListResp.Data) == 0 {
		t.Fatalf("任务列表为空")
	}

	targetTask := taskListResp.Data[0]

	// 2. 更新任务状态
	statusPayload := map[string]interface{}{
		"status":          "done",
		"sync_to_bitable": false,
	}
	b, _ := json.Marshal(statusPayload)
	reqStatus := httptest.NewRequest(http.MethodPut, "/api/tasks/"+targetTask.ID+"/status", bytes.NewReader(b))
	reqStatus.Header.Set("Content-Type", "application/json")
	wStatus := httptest.NewRecorder()
	mux.ServeHTTP(wStatus, reqStatus)

	if wStatus.Code != http.StatusOK {
		t.Fatalf("更新任务状态失败，状态码: %d", wStatus.Code)
	}

	// 3. 发起新话题 / 创建关联会话
	dispatchPayload := model.DispatchTaskReq{
		TaskID:            targetTask.ID,
		ConversationTitle: "单测发起协同讨论",
		InitialPrompt:     "测试指令提问",
	}
	db, _ := json.Marshal(dispatchPayload)
	reqDisp := httptest.NewRequest(http.MethodPost, "/api/tasks-dispatch", bytes.NewReader(db))
	reqDisp.Header.Set("Content-Type", "application/json")
	wDisp := httptest.NewRecorder()
	mux.ServeHTTP(wDisp, reqDisp)

	if wDisp.Code != http.StatusOK {
		t.Fatalf("发起话题失败，状态码: %d, 返回: %s", wDisp.Code, wDisp.Body.String())
	}

	var dispResp struct {
		Code int `json:"code"`
		Data struct {
			Conversation *model.Conversation `json:"conversation"`
		} `json:"data"`
	}
	_ = json.NewDecoder(wDisp.Body).Decode(&dispResp)
	createdConv := dispResp.Data.Conversation
	if createdConv == nil {
		t.Fatalf("发起话题后返回的会话为空")
	}

	// 4. 在该会话内发送消息
	msgPayload := model.SendMessageReq{
		Content: "请给出测试建议",
	}
	mb, _ := json.Marshal(msgPayload)
	reqMsg := httptest.NewRequest(http.MethodPost, "/api/conversations/"+createdConv.ID+"/messages", bytes.NewReader(mb))
	reqMsg.Header.Set("Content-Type", "application/json")
	wMsg := httptest.NewRecorder()
	mux.ServeHTTP(wMsg, reqMsg)

	if wMsg.Code != http.StatusOK {
		t.Fatalf("发送消息失败: %s", wMsg.Body.String())
	}

	// 5. 获取会话消息列表并校验
	reqGetMsgs := httptest.NewRequest(http.MethodGet, "/api/conversations/"+createdConv.ID+"/messages", nil)
	wGetMsgs := httptest.NewRecorder()
	mux.ServeHTTP(wGetMsgs, reqGetMsgs)

	var msgsResp struct {
		Code int              `json:"code"`
		Data []*model.Message `json:"data"`
	}
	_ = json.NewDecoder(wGetMsgs.Body).Decode(&msgsResp)

	if len(msgsResp.Data) < 1 {
		t.Errorf("期望至少有1条消息（本人发送的消息），实际有 %d 条", len(msgsResp.Data))
	}
}

func TestTasksAPI_GeneralConversation(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	// 发起不关联开发项的通用协同话题 (类似呆呆鸟自由问答)
	dispatchPayload := model.DispatchTaskReq{
		TaskID:            "", // 不选择开发项
		ConversationTitle: "自由技术咨询探讨",
		InitialPrompt:     "请问如何使用 Go 实现高效并发工作池？",
	}
	db, _ := json.Marshal(dispatchPayload)
	reqDisp := httptest.NewRequest(http.MethodPost, "/api/tasks-dispatch", bytes.NewReader(db))
	reqDisp.Header.Set("Content-Type", "application/json")
	wDisp := httptest.NewRecorder()
	mux.ServeHTTP(wDisp, reqDisp)

	if wDisp.Code != http.StatusOK {
		t.Fatalf("发起不关联开发项话题失败，状态码: %d, 返回: %s", wDisp.Code, wDisp.Body.String())
	}

	var dispResp struct {
		Code int `json:"code"`
		Data struct {
			Conversation *model.Conversation `json:"conversation"`
		} `json:"data"`
	}
	_ = json.NewDecoder(wDisp.Body).Decode(&dispResp)
	createdConv := dispResp.Data.Conversation
	if createdConv == nil {
		t.Fatalf("发起自由会话后返回的会话为空")
	}
	if createdConv.TaskID != "" || createdConv.TaskCode != "" {
		t.Errorf("期望通用会话 TaskID 和 TaskCode 为空，实际 TaskID=%s, TaskCode=%s", createdConv.TaskID, createdConv.TaskCode)
	}

	// 测试获取所有会话列表
	reqAll := httptest.NewRequest(http.MethodGet, "/api/conversations", nil)
	wAll := httptest.NewRecorder()
	mux.ServeHTTP(wAll, reqAll)
	if wAll.Code != http.StatusOK {
		t.Fatalf("获取所有会话失败，状态码: %d", wAll.Code)
	}

	// 测试获取通用会话列表
	reqGen := httptest.NewRequest(http.MethodGet, "/api/conversations?task_id=general", nil)
	wGen := httptest.NewRecorder()
	mux.ServeHTTP(wGen, reqGen)
	if wGen.Code != http.StatusOK {
		t.Fatalf("获取通用会话失败，状态码: %d", wGen.Code)
	}
}

func TestAuthStatus_NoTokenLeak(t *testing.T) {
	_, mux, cleanup := newTestServer(t, &model.FeishuUserAuth{
		AccessToken:     "u-secret-access-token-xyz",
		RefreshToken:    "ur-secret-refresh-token-xyz",
		TokenType:       "Bearer",
		ExpiresAt:       time.Now().Add(time.Hour),
		RefreshExpireAt: time.Now().Add(24 * time.Hour),
		OpenID:          "ou_test",
		Name:            "测试用户",
		AuthType:        "manual",
		AuthorizedAt:    time.Now(),
	})
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/feishu/auth/status", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	for _, bad := range []string{"access_token", "refresh_token", "u-secret-access-token-xyz", "ur-secret-refresh-token-xyz"} {
		if strings.Contains(body, bad) {
			t.Errorf("auth/status 响应不应包含 %q: %s", bad, body)
		}
	}

	var res struct {
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if _, ok := res.Data["need_reauth"]; !ok {
		t.Errorf("auth/status 响应应包含 need_reauth 字段: %s", body)
	}
	if _, ok := res.Data["auth_info"].(map[string]interface{}); !ok {
		t.Errorf("auth/status 响应应包含 auth_info 对象: %s", body)
	}
	ua, _ := res.Data["user_auth"].(map[string]interface{})
	if ua == nil || ua["name"] != "测试用户" {
		t.Errorf("期望 user_auth.name=测试用户，实际 %v", res.Data["user_auth"])
	}
}

func TestWriteGuard_CrossSiteOriginForbidden(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/feishu/auth/clear", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example.com")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("跨站 Origin 期望 403，实际 %d: %s", w.Code, w.Body.String())
	}

	// 本机来源（端口任意）允许
	req2 := httptest.NewRequest(http.MethodPost, "/api/feishu/auth/clear", strings.NewReader("{}"))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Origin", "http://localhost:5173")
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code == http.StatusForbidden {
		t.Fatalf("本机 Origin 不应被拒绝: %s", w2.Body.String())
	}
}

func TestWriteGuard_NonJSONContentType(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/tasks-dispatch", strings.NewReader("task_id=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("非 JSON Content-Type 期望 415，实际 %d", w.Code)
	}

	// 未带 Content-Type 同样拒绝
	req2 := httptest.NewRequest(http.MethodPost, "/api/feishu/auth/clear", nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("缺少 Content-Type 期望 415，实际 %d", w2.Code)
	}

	// test-bitable 只接受 POST
	req3 := httptest.NewRequest(http.MethodGet, "/api/feishu/auth/test-bitable", nil)
	w3 := httptest.NewRecorder()
	mux.ServeHTTP(w3, req3)
	if w3.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET test-bitable 期望 405，实际 %d", w3.Code)
	}
}

func TestUnknownSubPaths_NotFound(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	for _, p := range []string{
		"/api/tasks/any-id/unknown",
		"/api/tasks/any-id/status/extra",
		"/api/conversations/conv_x/unknown",
		"/api/conversations/conv_x",
		"/api/conversations/conv_not_exist/messages",
		"/api/feishu/webhook", // 事件回调已删除（工作台仅本机运行，靠轮询）
	} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s 期望 404，实际 %d", p, w.Code)
		}
	}
}

func TestUpdateTaskStatus_Validation(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	tasks := listTasks(t, mux)
	if len(tasks) == 0 {
		t.Fatalf("任务列表为空")
	}

	put := func(id, status string) int {
		b, _ := json.Marshal(map[string]interface{}{"status": status})
		req := httptest.NewRequest(http.MethodPut, "/api/tasks/"+id+"/status", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w.Code
	}

	if code := put(tasks[0].ID, "not_a_status"); code != http.StatusBadRequest {
		t.Errorf("非法状态期望 400，实际 %d", code)
	}
	if code := put("task_not_exist_xyz", "done"); code != http.StatusNotFound {
		t.Errorf("任务不存在期望 404，实际 %d", code)
	}
	if code := put(tasks[0].ID, string(model.StatusInProgress)); code != http.StatusOK {
		t.Errorf("合法状态期望 200，实际 %d", code)
	}
}

func listTasks(t *testing.T, mux *http.ServeMux) []*model.Task {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks?only_mine=false", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	var resp struct {
		Data []*model.Task `json:"data"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("解析任务列表失败: %v", err)
	}
	return resp.Data
}

func TestStatusOptions(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/bitable/status-options", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status-options 期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Code int `json:"code"`
		Data struct {
			Options []string `json:"options"`
			Field   string   `json:"field"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if res.Code != 0 {
		t.Errorf("期望 code=0，实际 %d", res.Code)
	}
	if res.Data.Field != "开发状态" {
		t.Errorf("期望 field=开发状态，实际 %q", res.Data.Field)
	}
	if res.Data.Options == nil {
		t.Errorf("options 应为数组（可为空），实际 null: %s", w.Body.String())
	}

	// 只接受 GET
	reqPost := httptest.NewRequest(http.MethodPost, "/api/bitable/status-options", strings.NewReader("{}"))
	reqPost.Header.Set("Content-Type", "application/json")
	wPost := httptest.NewRecorder()
	mux.ServeHTTP(wPost, reqPost)
	if wPost.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status-options 期望 405，实际 %d", wPost.Code)
	}
}

func TestUpdateTaskStatusOption_InvalidOption(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	tasks := listTasks(t, mux)
	if len(tasks) == 0 {
		t.Fatalf("任务列表为空")
	}
	put := func(id string, body map[string]interface{}) int {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPut, "/api/tasks/"+id+"/status", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w.Code
	}

	// 非法选项：选项列表可取到时 400，否则由服务层报错，均不得返回 200
	if code := put(tasks[0].ID, map[string]interface{}{"status_option": "不存在的状态_xyz"}); code == http.StatusOK {
		t.Errorf("非法 status_option 不应返回 200")
	}
	// 任务不存在
	if code := put("task_not_exist_xyz", map[string]interface{}{"status_option": "已完成"}); code != http.StatusNotFound {
		t.Errorf("任务不存在期望 404，实际 %d", code)
	}
	// status_option 与 status 都为空
	if code := put(tasks[0].ID, map[string]interface{}{"status_option": "  "}); code != http.StatusBadRequest {
		t.Errorf("空状态期望 400，实际 %d", code)
	}
}

func TestUserAuthErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{feishu.ErrUserAuthRequired, true},
		{feishu.ErrUserAuthExpired, true},
		{fmt.Errorf("发送话题回复失败: %w", feishu.ErrUserAuthRequired), true},
		{fmt.Errorf("外层: %w", fmt.Errorf("内层: %w", feishu.ErrUserAuthExpired)), true},
		{errors.New("飞书接口超时"), false},
		{service.ErrWritebackFailed, false},
		{nil, false},
	}
	for i, c := range cases {
		if got := isUserAuthError(c.err); got != c.want {
			t.Errorf("case %d: isUserAuthError(%v)=%v，期望 %v", i, c.err, got, c.want)
		}
	}

	h := &Handler{}
	w := httptest.NewRecorder()
	h.serviceError(w, http.StatusInternalServerError, "发送消息失败: ", fmt.Errorf("x: %w", feishu.ErrUserAuthRequired))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("授权类错误期望 401，实际 %d", w.Code)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body["code"] != float64(codeNeedAuth) || body["need_auth"] != true {
		t.Errorf("期望 code=40100 且 need_auth=true，实际 %v", body)
	}

	w2 := httptest.NewRecorder()
	h.serviceError(w2, http.StatusInternalServerError, "发送消息失败: ", errors.New("boom"))
	if w2.Code != http.StatusInternalServerError {
		t.Errorf("普通错误期望 500，实际 %d", w2.Code)
	}
	if strings.Contains(w2.Body.String(), "need_auth") {
		t.Errorf("普通错误不应带 need_auth: %s", w2.Body.String())
	}
}

func TestDevDocInfo(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/dev-doc", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("dev-doc 期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	for _, k := range []string{"exists", "url", "created_at"} {
		if _, ok := res.Data[k]; !ok {
			t.Errorf("dev-doc 响应缺少 %s: %s", k, w.Body.String())
		}
	}

	// rotate 只接受 POST
	req2 := httptest.NewRequest(http.MethodGet, "/api/dev-doc/rotate", nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET dev-doc/rotate 期望 405，实际 %d", w2.Code)
	}
}

func postJSON(mux *http.ServeMux, target string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func convListHas(t *testing.T, mux *http.ServeMux, url, id string) bool {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s 期望 200，实际 %d: %s", url, w.Code, w.Body.String())
	}
	var res struct {
		Data []*model.Conversation `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("解析会话列表失败: %v", err)
	}
	for _, c := range res.Data {
		if c != nil && c.ID == id {
			return true
		}
	}
	return false
}

func TestConversationBindingAPI(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	wDisp := postJSON(mux, "/api/tasks-dispatch", model.DispatchTaskReq{
		TaskID:            "task_001",
		ConversationTitle: "绑定验收",
		InitialPrompt:     "从开发项进入",
	})
	if wDisp.Code != http.StatusOK {
		t.Fatalf("发起话题失败: %d %s", wDisp.Code, wDisp.Body.String())
	}
	var disp struct {
		Data struct {
			Conversation *model.Conversation `json:"conversation"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wDisp.Body.Bytes(), &disp); err != nil || disp.Data.Conversation == nil {
		t.Fatalf("解析发起结果失败: %v %s", err, wDisp.Body.String())
	}
	conv := disp.Data.Conversation
	if conv.TaskID != "task_001" || conv.TaskCode == "" {
		t.Fatalf("带编号新建应默认绑定: %+v", conv)
	}
	if !convListHas(t, mux, "/api/conversations?task_id=task_001", conv.ID) {
		t.Fatal("默认绑定后，按开发项筛选应包含该话题")
	}

	empty := ""
	wUnbind := postJSON(mux, "/api/conversations/"+conv.ID+"/binding", map[string]*string{"task_id": &empty})
	if wUnbind.Code != http.StatusOK {
		t.Fatalf("去掉绑定失败: %d %s", wUnbind.Code, wUnbind.Body.String())
	}
	var unbound struct {
		Data *model.Conversation `json:"data"`
	}
	if err := json.Unmarshal(wUnbind.Body.Bytes(), &unbound); err != nil || unbound.Data == nil {
		t.Fatalf("解析解绑结果失败: %v", err)
	}
	if unbound.Data.TaskID != "" || unbound.Data.TaskCode != "" || !unbound.Data.BindingManual {
		t.Fatalf("解绑响应未清空绑定: %+v", unbound.Data)
	}
	if convListHas(t, mux, "/api/conversations?task_id=task_001", conv.ID) {
		t.Fatal("去掉绑定后仍算在原开发项下")
	}
	if !convListHas(t, mux, "/api/conversations?task_id=general", conv.ID) {
		t.Fatal("去掉绑定后应出现在通用会话")
	}

	wMsg := postJSON(mux, "/api/conversations/"+conv.ID+"/messages", model.SendMessageReq{Content: "解绑后继续发"})
	if wMsg.Code != http.StatusOK {
		t.Fatalf("去掉绑定后发消息失败: %d %s", wMsg.Code, wMsg.Body.String())
	}

	task2 := "task_002"
	wBind := postJSON(mux, "/api/conversations/"+conv.ID+"/binding", map[string]*string{"task_id": &task2})
	if wBind.Code != http.StatusOK {
		t.Fatalf("重新绑定失败: %d %s", wBind.Code, wBind.Body.String())
	}
	if !convListHas(t, mux, "/api/conversations?task_id=task_002", conv.ID) {
		t.Fatal("重新绑定后应算在新开发项下")
	}
	if convListHas(t, mux, "/api/conversations?task_id=task_001", conv.ID) {
		t.Fatal("重新绑定后不应再算在原开发项下")
	}

	missingTask := "task_missing"
	wBad := postJSON(mux, "/api/conversations/"+conv.ID+"/binding", map[string]*string{"task_id": &missingTask})
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("不存在的开发项期望 400，实际 %d %s", wBad.Code, wBad.Body.String())
	}
	wMissingConv := postJSON(mux, "/api/conversations/conv_missing/binding", map[string]*string{"task_id": &empty})
	if wMissingConv.Code != http.StatusNotFound {
		t.Fatalf("不存在的会话期望 404，实际 %d", wMissingConv.Code)
	}
	wNoField := postJSON(mux, "/api/conversations/"+conv.ID+"/binding", map[string]string{})
	if wNoField.Code != http.StatusBadRequest {
		t.Fatalf("缺少 task_id 期望 400，实际 %d", wNoField.Code)
	}

	// 成员与管理员同一写权限，不要求管理员
	h.assumeUser = &model.WorkbenchUser{
		OpenID: "ou_member_0123456789abcd",
		Name:   "成员",
		Role:   model.RoleMember,
	}
	task1 := "task_001"
	wMember := postJSON(mux, "/api/conversations/"+conv.ID+"/binding", map[string]*string{"task_id": &task1})
	if wMember.Code != http.StatusOK {
		t.Fatalf("成员应能改绑定，实际 %d %s", wMember.Code, wMember.Body.String())
	}

	h.assumeUser = nil
	wAnon := postJSON(mux, "/api/conversations/"+conv.ID+"/binding", map[string]*string{"task_id": &empty})
	if wAnon.Code != http.StatusUnauthorized {
		t.Fatalf("未登录期望 401，实际 %d %s", wAnon.Code, wAnon.Body.String())
	}
}

// 后台飞书同步占着令牌锁时，开发清单、字段和状态选项必须马上返回。手动刷新仍要排队等这把锁。
func TestDevListReads_NotBlockedByFeishuLock(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	release := make(chan struct{})
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unlock)

	started := make(chan struct{})
	go func() {
		h.svc.WithActor("ou_blocker", func() {
			close(started)
			<-release
		})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("未能占住飞书令牌锁")
	}

	for _, path := range []string{
		"/api/tasks?only_mine=false",
		"/api/bitable/fields",
		"/api/bitable/status-options",
		"/api/auth/me",
		"/api/user-avatars",
	} {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func(p string) {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			done <- w
		}(path)
		select {
		case got := <-done:
			if got.Code != http.StatusOK {
				t.Fatalf("%s 失败 %d %s", path, got.Code, got.Body.String())
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("%s 被飞书令牌锁堵住", path)
		}
	}

	postDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/api/tasks-sync?force=true", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		postDone <- w.Code
	}()
	select {
	case code := <-postDone:
		t.Fatalf("强制刷新不应绕过飞书令牌锁，却已返回 %d", code)
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case code := <-postDone:
		if code != http.StatusOK {
			t.Fatalf("释放锁后刷新失败 %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("释放锁后刷新没有返回")
	}
}

// 后台飞书同步占着令牌锁时，读本地消息必须马上返回。发消息仍要排队等这把锁。
func TestGetMessages_NotBlockedByFeishuLock(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	release := make(chan struct{})
	var once sync.Once
	unlock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unlock)

	started := make(chan struct{})
	go func() {
		h.svc.WithActor("ou_blocker", func() {
			close(started)
			<-release
		})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("未能占住飞书令牌锁")
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/conversations/conv_001_1/messages", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		done <- w
	}()
	var got *httptest.ResponseRecorder
	select {
	case got = <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("读取本地消息被飞书令牌锁堵住")
	}
	if got.Code != http.StatusOK {
		t.Fatalf("读取本地消息失败 %d %s", got.Code, got.Body.String())
	}
	var body struct {
		Code int              `json:"code"`
		Data []*model.Message `json:"data"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != 0 || len(body.Data) == 0 {
		t.Fatalf("应立刻返回本地消息: code=%d n=%d", body.Code, len(body.Data))
	}

	postDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/api/conversations/conv_001_1/messages", strings.NewReader(`{"content":"锁后面的发送"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		postDone <- w.Code
	}()
	select {
	case code := <-postDone:
		t.Fatalf("发消息不应绕过飞书令牌锁，却已返回 %d", code)
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case code := <-postDone:
		if code != http.StatusOK {
			t.Fatalf("释放锁后发消息失败 %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("释放锁后发消息没有返回")
	}
}

func TestConversationBindingAPI_MultiTaskIDs(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	w := postJSON(mux, "/api/conversations/conv_001_1/binding", map[string][]string{"task_ids": {"task_002", "task_003", "task_004"}})
	if w.Code != http.StatusOK {
		t.Fatalf("多选绑定失败: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data *model.Conversation `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Data == nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(resp.Data.TaskIDs) != 3 || resp.Data.TaskID != "task_002" || len(resp.Data.TaskCodes) != 3 {
		t.Fatalf("响应绑定 = %+v", resp.Data)
	}
	for _, id := range []string{"task_002", "task_003", "task_004"} {
		if !convListHas(t, mux, "/api/conversations?task_id="+id, "conv_001_1") {
			t.Fatalf("%s 下应能看到该话题", id)
		}
	}
	if w := postJSON(mux, "/api/conversations/conv_001_1/binding", map[string][]string{"task_ids": {"task_002", "task_missing"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("含不存在的开发项期望 400，实际 %d", w.Code)
	}
	w = postJSON(mux, "/api/conversations/conv_001_1/binding", map[string][]string{"task_ids": {}})
	if w.Code != http.StatusOK {
		t.Fatalf("清空失败: %d %s", w.Code, w.Body.String())
	}
	if !convListHas(t, mux, "/api/conversations?task_id=general", "conv_001_1") {
		t.Fatal("清空后应归入通用会话")
	}
}
