package feishu

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func (s *IMService) FetchContactUser(openID string) (name, avatar string, err error) {
	return fetchContactUser(openID, s.client.DoTenantRequest)
}

func (s *IMService) FetchContactUserAsUser(openID string) (name, avatar string, err error) {
	return fetchContactUser(openID, s.client.DoUserRequest)
}

func fetchContactUser(openID string, request func(string, string, any) ([]byte, error)) (string, string, error) {
	if !strings.HasPrefix(openID, "ou_") || !ValidResourceID(openID) {
		return "", "", fmt.Errorf("飞书 open_id 无效")
	}
	raw, err := request("GET", "/open-apis/contact/v3/users/"+url.PathEscape(openID)+"?user_id_type=open_id", nil)
	if err != nil {
		return "", "", err
	}
	data, err := parseEnvelope(raw, "读取飞书人员资料")
	if err != nil {
		return "", "", err
	}
	var result struct {
		User struct {
			Name   string `json:"name"`
			Avatar struct {
				Large  string `json:"avatar_240"`
				Small  string `json:"avatar_72"`
				Origin string `json:"avatar_origin"`
			} `json:"avatar"`
		} `json:"user"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return "", "", err
	}
	avatar := result.User.Avatar.Large
	if avatar == "" {
		avatar = result.User.Avatar.Small
	}
	if avatar == "" {
		avatar = result.User.Avatar.Origin
	}
	return strings.TrimSpace(result.User.Name), strings.TrimSpace(avatar), nil
}
