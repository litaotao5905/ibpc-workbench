package feishu

import (
	"context"
	"encoding/json"
	"fmt"

	"ibpc-workbench/config"
	"ibpc-workbench/model"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/larksuite/oapi-sdk-go/v3/ws"
)

// ReceivedMessage 是工作台处理群消息事件所需的字段。
type ReceivedMessage struct {
	ChatID, MessageID, RootID, ParentID, ThreadID string
	raw                                           rawFeishuMessage
}

// NeedsFetch 判断事件是否需要从消息详情接口补齐内容。
func (m ReceivedMessage) NeedsFetch() bool {
	return m.raw.MsgType == "interactive" || m.raw.MsgType == "merge_forward" || !json.Valid([]byte(m.raw.Body.Content))
}

// ParseReceivedMessage 复用话题历史的消息解析规则。详情补拉使用应用身份。
func (s *IMService) ParseReceivedMessage(event ReceivedMessage) (*model.Message, error) {
	if !event.NeedsFetch() {
		return s.parseFeishuMessage(event.raw), nil
	}
	items, err := fetchMessageItems(event.MessageID, s.client.DoTenantRequest)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.MessageID != event.MessageID || item.Deleted || (item.ChatID != "" && item.ChatID != event.ChatID) {
			continue
		}
		msg := s.parseFeishuMessage(item)
		if msg.MsgType == "merge_forward" {
			msg.Content = s.renderMergeForwardItems(event.MessageID, items)
		}
		return msg, nil
	}
	return nil, fmt.Errorf("未取得飞书消息 %s 的详情", event.MessageID)
}

func eventString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func receiveMessage(data *larkim.P2MessageReceiveV1Data) ReceivedMessage {
	m := data.Message
	event := ReceivedMessage{
		ChatID: eventString(m.ChatId), MessageID: eventString(m.MessageId),
		RootID: eventString(m.RootId), ParentID: eventString(m.ParentId), ThreadID: eventString(m.ThreadId),
	}
	event.raw = rawFeishuMessage{
		MessageID: event.MessageID, RootID: event.RootID, ParentID: event.ParentID, ThreadID: event.ThreadID,
		MsgType: eventString(m.MessageType), CreateTime: eventString(m.CreateTime),
	}
	event.raw.Body.Content = eventString(m.Content)
	if sender := data.Sender; sender != nil {
		event.raw.Sender.SenderType = eventString(sender.SenderType)
		if event.raw.Sender.SenderType == "bot" {
			event.raw.Sender.SenderType = "app"
		}
		if id := sender.SenderId; id != nil {
			event.raw.Sender.ID = eventString(id.OpenId)
		}
	}
	for _, mention := range m.Mentions {
		if mention == nil {
			continue
		}
		rm := rawMention{Key: eventString(mention.Key), Name: eventString(mention.Name)}
		if mention.Id != nil {
			if oid := eventString(mention.Id.OpenId); oid != "" {
				if b, err := json.Marshal(oid); err == nil {
					rm.ID = b
				}
			}
		}
		event.raw.Mentions = append(event.raw.Mentions, rm)
	}
	return event
}

// ListenMessageEvents 随 ctx 接收群消息事件，连接及重连由飞书 SDK 管理。
func ListenMessageEvents(ctx context.Context, cfg config.FeishuConfig, ready func(bool), handle func(ReceivedMessage) error) error {
	dispatch := dispatcher.NewEventDispatcher("", "").
		OnP2ChatMemberBotAddedV1(func(context.Context, *larkim.P2ChatMemberBotAddedV1) error { return nil }).
		OnP2ChatMemberBotDeletedV1(func(context.Context, *larkim.P2ChatMemberBotDeletedV1) error { return nil })
	dispatch.OnP2MessageReceiveV1(func(_ context.Context, event *larkim.P2MessageReceiveV1) error {
		if ctx.Err() != nil || event == nil || event.Event == nil || event.Event.Message == nil {
			return nil
		}
		if eventString(event.Event.Message.ChatType) == "p2p" {
			return nil
		}
		message := receiveMessage(event.Event)
		if message.ChatID == "" || message.MessageID == "" {
			return nil
		}
		return handle(message)
	})
	client := ws.NewClient(cfg.AppID, cfg.AppSecret, ws.WithDomain(cfg.BaseURL), ws.WithEventHandler(dispatch),
		ws.WithOnReady(func() { ready(true) }), ws.WithOnReconnected(func() { ready(true) }),
		ws.WithOnDisconnected(func() { ready(false) }))
	defer ready(false)
	return client.Start(ctx)
}
