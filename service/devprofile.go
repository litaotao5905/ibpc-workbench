package service

import (
	"fmt"
	"log"
	"strings"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
)

// GetDevProfile 某个用户保存的开发者画像（开发机 / Git）。没有保存过则返回零值（端口 22），不会返回别人的数据。
func (s *WorkbenchService) GetDevProfile(openID string) model.DeveloperProfile {
	if p := s.store.GetDevProfile(strings.TrimSpace(openID)); p != nil {
		dev := *p
		dev.NormalizeRepos() // 旧版单仓库画像读出时迁移成仓库列表
		return dev
	}
	return model.DeveloperProfile{Server: model.ServerProfile{Port: 22}}
}

// SaveDevProfile 保存登录人自己的画像：把页面提交的值合并进已保存的画像
// （空值与「******」掩码视为未修改，规则见 config.MergeDeveloperProfile）。返回合并后的完整画像。
func (s *WorkbenchService) SaveDevProfile(actor Actor, req model.DeveloperProfile) (model.DeveloperProfile, error) {
	if actor.OpenID == "" {
		return model.DeveloperProfile{}, ErrNoActor
	}
	merged := config.MergeDeveloperProfile(s.GetDevProfile(actor.OpenID), req)
	merged.FeishuOpenID = actor.OpenID // 画像只属于它的主人，不接受页面提交的归属
	if strings.TrimSpace(merged.DeveloperName) == "" {
		merged.DeveloperName = actor.Name
	}
	if err := s.store.SaveDevProfile(actor.OpenID, &merged); err != nil {
		return model.DeveloperProfile{}, fmt.Errorf("保存个人开发机与 Git 信息失败: %w", err)
	}
	return merged, nil
}

// FilterName 「和我相关」过滤用的姓名：本人在个人配置里填的「我的姓名 / 开发者过滤标识」，没填则用飞书姓名。
func (s *WorkbenchService) FilterName(actor Actor) string {
	if p := s.store.GetDevProfile(actor.OpenID); p != nil && strings.TrimSpace(p.DeveloperName) != "" {
		return strings.TrimSpace(p.DeveloperName)
	}
	return actor.Name
}

// warnLegacyDeveloperConfig 旧版 config.yaml 里的 developer 段已不再使用，却可能还留着密码和 Token，启动时提醒一次。
func (s *WorkbenchService) warnLegacyDeveloperConfig() {
	dev := s.cfg.Snapshot().Developer
	if dev.Server.Password != "" || dev.Server.SSHKey != "" || dev.Git.Token != "" {
		log.Printf("⚠️ config.yaml 里的 developer 段已不再使用（开发机 / Git 信息改为按人保存，每个人在「个人配置」里自己填写），" +
			"其中残留的密码 / 私钥 / Token 请手动删除，并按需更换这些凭据")
	}
}
