package feishu

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ibpc-workbench/model"
)

// 拉话题消息时列表接口与单条接口都必须带 card_msg_content_type=user_card_content，卡片解析为完整 Markdown
func TestFetchThreadMessages_RequestsFullCardContent(t *testing.T) {
	var tenantCalls int32
	var mu sync.Mutex
	var queries []string
	cardV1 := readTestdata(t, "card_v1_status.json")
	degraded := readTestdata(t, "card_degraded.json")

	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/im/v1/messages/om_root", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, "single:"+r.URL.RawQuery)
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
			map[string]any{"message_id": "om_root", "thread_id": "omt_1", "msg_type": "text", "create_time": "1700000000000",
				"sender": map[string]any{"id": "ou_x", "sender_type": "user"}, "body": map[string]any{"content": `{"text":"根消息"}`}},
		}}})
	})
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, "list:"+r.URL.RawQuery)
		mu.Unlock()
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": []any{
			map[string]any{"message_id": "om_card", "msg_type": "interactive", "create_time": "1700000001000",
				"sender": map[string]any{"id": "cli_bot", "sender_type": "app"}, "body": map[string]any{"content": cardV1}},
			map[string]any{"message_id": "om_degraded", "msg_type": "interactive", "create_time": "1700000002000",
				"sender": map[string]any{"id": "cli_bot", "sender_type": "app"}, "body": map[string]any{"content": degraded}},
		}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	msgs, err := s.FetchThreadMessages("omt_1", "om_root")
	if err != nil {
		t.Fatalf("FetchThreadMessages: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 2 {
		t.Fatalf("请求次数 = %d, want 2: %v", len(queries), queries)
	}
	for _, q := range queries {
		if !strings.Contains(q, "card_msg_content_type=user_card_content") {
			t.Errorf("请求缺少 card_msg_content_type 参数: %s", q)
		}
	}
	if len(msgs) != 3 {
		t.Fatalf("消息数 = %d, want 3（降级卡片不再被丢弃，而是标注获取失败）", len(msgs))
	}
	if !strings.Contains(msgs[1].Content, "| 任务 | 状态 | 耗时 |") || !msgs[1].IsCard || msgs[1].Thinking != "" {
		t.Errorf("卡片解析异常: %+v", msgs[1])
	}
	if msgs[2].Content != cardFetchFailedText {
		t.Errorf("降级卡片应标注 %q，实际 %q", cardFetchFailedText, msgs[2].Content)
	}
	for _, m := range msgs {
		if strings.Contains(m.Content, cardDegradedMarker) {
			t.Errorf("解析结果不得出现降级提示文字: %q", m.Content)
		}
	}
	if n := atomic.LoadInt32(&tenantCalls); n != 0 {
		t.Errorf("拉消息必须使用个人身份，tenant calls = %d", n)
	}
}

func TestFetchThreadLatest_PageSizeOneDesc(t *testing.T) {
	var tenantCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("container_id_type") != "thread" || q.Get("container_id") != "omt_9" ||
			q.Get("sort_type") != "ByCreateTimeDesc" || q.Get("page_size") != "1" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": true, "items": []any{
			map[string]any{"message_id": "om_latest", "create_time": "1700000005123", "msg_type": "text"},
		}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	id, at, err := s.FetchThreadLatest("omt_9")
	if err != nil {
		t.Fatalf("FetchThreadLatest: %v", err)
	}
	if id != "om_latest" || at.UnixMilli() != 1700000005123 {
		t.Fatalf("got id=%q at=%v", id, at)
	}

	// 未授权：不发请求，返回 ErrUserAuthRequired
	s2 := NewIMService(NewClient(cfg), cfg)
	if _, _, err := s2.FetchThreadLatest("omt_9"); err == nil || !strings.Contains(err.Error(), ErrUserAuthRequired.Error()) {
		t.Fatalf("未授权时应返回 ErrUserAuthRequired, got %v", err)
	}
	// 空话题直接返回
	if id, _, err := s.FetchThreadLatest(""); err != nil || id != "" {
		t.Fatalf("空话题应直接返回: %q %v", id, err)
	}
}

func TestFetchThreadIncremental_NewestFirstStopsAtSince(t *testing.T) {
	var listCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/im/v1/messages/om_root", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("根消息已在缓存中时不应再请求单条接口")
	})
	msg := func(id string, sec int64, text string) map[string]any {
		return map[string]any{"message_id": id, "msg_type": "text", "create_time": strconv.FormatInt(sec*1000, 10),
			"sender": map[string]any{"id": "ou_x", "sender_type": "user"}, "body": map[string]any{"content": `{"text":"` + text + `"}`}}
	}
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&listCalls, 1)
		q := r.URL.Query()
		if q.Get("container_id_type") != "thread" || q.Get("container_id") != "omt_9" ||
			q.Get("sort_type") != "ByCreateTimeDesc" || q.Get("page_size") != "50" ||
			q.Get("card_msg_content_type") != "user_card_content" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		switch n {
		case 1: // 最新一页：都晚于 since
			if q.Get("page_token") != "" {
				t.Errorf("第一页不应带 page_token")
			}
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": true, "page_token": "p2",
				"items": []any{msg("om_5", 1700000009, "最新"), msg("om_4", 1700000008, "次新")}}})
		case 2: // 第二页：越过 since 即停
			if q.Get("page_token") != "p2" {
				t.Errorf("第二页应带 page_token=p2, got %q", q.Get("page_token"))
			}
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": true, "page_token": "p3",
				"items": []any{map[string]any{"message_id": "om_3", "msg_type": "text", "create_time": "1700000001500", "body": map[string]any{"content": `{"text":"边界"}`}}, msg("om_2", 1700000000, "旧"), msg("om_1", 1699999999, "更旧")}}})
		default:
			t.Errorf("越过 since 后不应再翻页")
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false}})
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	msgs, err := s.FetchThreadIncremental("omt_9", "om_1", time.Unix(1700000001, 500e6), false)
	if err != nil {
		t.Fatalf("FetchThreadIncremental: %v", err)
	}
	if atomic.LoadInt32(&listCalls) != 2 {
		t.Fatalf("应翻 2 页后停止，listCalls=%d", listCalls)
	}
	var ids []string
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, ",") != "om_3,om_4,om_5" {
		t.Fatalf("应按升序返回 since 起的消息（含该秒）: %v", ids)
	}

	if _, err := s.FetchThreadIncremental("omt_9", "om_1", time.Time{}, false); err == nil {
		t.Fatal("缺少起始时间时应返回错误")
	}
	if msgs, err := s.FetchThreadIncremental("", "", time.Unix(1700000001, 0), false); err != nil || msgs != nil {
		t.Fatalf("空话题应直接返回: %v %v", msgs, err)
	}
}

func TestFetchThreadIncremental_FetchesMissingRoot(t *testing.T) {
	var rootCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/im/v1/messages/om_root", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&rootCalls, 1)
		if !strings.Contains(r.URL.RawQuery, "card_msg_content_type=user_card_content") {
			t.Errorf("根消息请求缺少卡片参数: %s", r.URL.RawQuery)
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": []any{
			map[string]any{"message_id": "om_root", "thread_id": "omt_9", "msg_type": "text", "create_time": "1700000000000",
				"sender": map[string]any{"id": "ou_x", "sender_type": "user"}, "body": map[string]any{"content": `{"text":"根"}`}},
		}}})
	})
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": []any{
			map[string]any{"message_id": "om_2", "msg_type": "text", "create_time": "1700000002000",
				"sender": map[string]any{"id": "ou_x", "sender_type": "user"}, "body": map[string]any{"content": `{"text":"回复"}`}},
		}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)
	msgs, err := s.FetchThreadIncremental("omt_9", "om_root", time.Unix(1700000001, 0), true)
	if err != nil {
		t.Fatalf("FetchThreadIncremental: %v", err)
	}
	if atomic.LoadInt32(&rootCalls) != 1 {
		t.Fatalf("缺少根消息时应补拉一次，rootCalls=%d", rootCalls)
	}
	if len(msgs) != 2 || msgs[0].ID != "om_root" || msgs[1].ID != "om_2" {
		t.Fatalf("应同时包含回复和根消息: %+v", msgs)
	}
}

func TestFetchMessageByID(t *testing.T) {
	var tenantCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", tenantHandler(&tenantCalls))
	mux.HandleFunc("/open-apis/im/v1/messages/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Query().Get(cardMsgContentTypeKey) != cardMsgContentTypeVal {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		var items []any
		switch r.URL.Path {
		case "/open-apis/im/v1/messages/om_bot":
			if r.Header.Get("Authorization") != "Bearer t-tenant" {
				t.Errorf("expected tenant token, got %s", r.Header.Get("Authorization"))
			}
		case "/open-apis/im/v1/messages/om_user":
			if r.Header.Get("Authorization") != "Bearer "+testUserAccessToken {
				t.Errorf("expected user token, got %s", r.Header.Get("Authorization"))
			}
		}
		id := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/")
		if id != "om_missing" {
			items = []any{map[string]any{
				"message_id": id, "msg_type": "interactive",
				"sender": map[string]any{"id": "cli_bot", "sender_type": "app"},
				"body":   map[string]any{"content": `{"header":{"template":"green","title":{"content":"✅ Codex · 运行结束"}}}`},
			}}
		}
		writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"items": items}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	s := NewIMService(newUserAuthedClient(cfg), cfg)

	for id, fetch := range map[string]func(string) (*model.Message, error){
		"om_bot":  s.FetchMessageByIDAsBot,
		"om_user": s.FetchMessageByID,
	} {
		msg, err := fetch(id)
		if err != nil || msg == nil || msg.FeishuMsgID != id || msg.CardTemplate != "green" || msg.Content != "**✅ Codex · 运行结束**" {
			t.Fatalf("fetch %s: msg=%+v err=%v", id, msg, err)
		}
		if msg, err := fetch("om_missing"); msg != nil || err != nil {
			t.Fatalf("missing message: msg=%+v err=%v", msg, err)
		}
	}
}
