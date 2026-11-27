package feishu

import (
	"encoding/json"
	"testing"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestMentionOpenID_StringAndObject(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`"ou_abc"`, "ou_abc"},
		{`{"open_id":"ou_obj"}`, "ou_obj"},
		{`"all"`, ""},
		{`"@_all"`, ""},
		{`{"open_id":"all"}`, ""},
		{`null`, ""},
		{``, ""},
	}
	for _, tc := range cases {
		got := mentionOpenID(json.RawMessage(tc.raw))
		if got != tc.want {
			t.Errorf("mentionOpenID(%s) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestMentionOpenIDs_DedupSkipAll(t *testing.T) {
	ms := []rawMention{
		{Key: "@_user_1", Name: "甲", ID: json.RawMessage(`"ou_1"`)},
		{Key: "@_user_2", Name: "乙", ID: json.RawMessage(`{"open_id":"ou_2"}`)},
		{Key: "@_user_1", Name: "甲", ID: json.RawMessage(`"ou_1"`)},
		{Key: "@_all", Name: "所有人", ID: json.RawMessage(`"all"`)},
	}
	got := mentionOpenIDs(ms)
	if len(got) != 2 || got[0] != "ou_1" || got[1] != "ou_2" {
		t.Fatalf("got %#v", got)
	}
}

func TestReceiveMessage_FillsMentionOpenID(t *testing.T) {
	openID := "ou_event_user"
	key := "@_user_1"
	name := "事件用户"
	msgType := "text"
	chatID := "oc_1"
	msgID := "om_1"
	content := `{"text":"hi"}`
	data := &larkim.P2MessageReceiveV1Data{
		Sender: &larkim.EventSender{
			SenderType: strPtr("user"),
			SenderId:   &larkim.UserId{OpenId: strPtr("ou_sender")},
		},
		Message: &larkim.EventMessage{
			ChatId:      strPtr(chatID),
			MessageId:   strPtr(msgID),
			MessageType: strPtr(msgType),
			Content:     strPtr(content),
			Mentions: []*larkim.MentionEvent{{
				Key:  strPtr(key),
				Name: strPtr(name),
				Id:   &larkim.UserId{OpenId: strPtr(openID)},
			}},
		},
	}
	event := receiveMessage(data)
	if len(event.raw.Mentions) != 1 {
		t.Fatalf("mentions = %#v", event.raw.Mentions)
	}
	if got := mentionOpenID(event.raw.Mentions[0].ID); got != openID {
		t.Fatalf("mention open_id = %q, want %q", got, openID)
	}
	msg := newTestIMService().parseFeishuMessage(event.raw)
	if len(msg.MentionOpenIDs) != 1 || msg.MentionOpenIDs[0] != openID {
		t.Fatalf("MentionOpenIDs = %#v", msg.MentionOpenIDs)
	}
}

func strPtr(s string) *string { return &s }
