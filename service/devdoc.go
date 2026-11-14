package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

var ErrDevDocConfirmation = errors.New("确定更新文档吗？确认后才可更新飞书文档")

// SaveDevDoc writes the current project's saved development profile. Its caller
// holds the current user's Feishu identity via the HTTP route guard.
func (s *WorkbenchService) SaveDevDoc(actor Actor, rawURL string, confirmed bool) (updated bool, err error) {
	if err := s.requireActor(actor); err != nil {
		return false, err
	}
	s.devDocMu.Lock()
	defer s.devDocMu.Unlock()

	dev := s.effectiveDevProfile(actor.OpenID)
	if dev.IsEmpty() {
		return false, ErrDevProfileEmpty
	}
	snap := s.cfg.Snapshot()
	mock := devDocMockMode(&snap)
	old := s.store.GetDevDoc(actor.OpenID)
	url := strings.TrimSpace(rawURL)
	var token string
	var doc *feishu.SecureDocResult
	selected := url != ""
	switch {
	case selected:
		token, url, err = feishu.ParseDevDocURL(url)
		if err != nil {
			return false, err
		}
	case old != nil && old.Token != "" && old.Mock == mock:
		token, url, selected = old.Token, old.URL, old.UserSelected
	}
	if token == "" {
		doc, err = s.createDevDoc(nil, &dev)
	} else {
		if !confirmed {
			return false, ErrDevDocConfirmation
		}
		doc, err = s.updateDevDoc(token, url, actor.OpenID, &dev)
	}
	if err != nil {
		return false, err
	}
	if doc == nil || doc.DocToken == "" || doc.DocURL == "" {
		return false, errors.New("凭据文档结果为空")
	}

	at := time.Now()
	if old != nil && old.Token == doc.DocToken && !old.CreatedAt.IsZero() {
		at = old.CreatedAt
	}
	hash := doc.ContentHash
	if hash == "" {
		hash = feishu.DevProfileHash(&dev)
	}
	rec := &model.DevDocRecord{
		Token: doc.DocToken, URL: doc.DocURL, Hash: hash,
		OwnerOpenID: actor.OpenID, Mock: mock, UserSelected: selected, CreatedAt: at,
	}
	if err := s.store.SaveDevDoc(actor.OpenID, rec); err != nil {
		return false, fmt.Errorf("文档已写入，但未能保存文档链接：%w", err)
	}
	return token != "", nil
}
