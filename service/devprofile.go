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
	if p := s.accountStore.GetDevProfile(strings.TrimSpace(openID)); p != nil {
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
	if req.ConnectionNotes != nil && len(*req.ConnectionNotes) > maxConnectionNotesBytes {
		return model.DeveloperProfile{}, ErrConnectionNotesTooLong
	}
	if err := model.ValidateServerCredentials(req.Server.Credentials); err != nil {
		return model.DeveloperProfile{}, err
	}
	merged := config.MergeDeveloperProfile(s.GetDevProfile(actor.OpenID), req)
	merged.FeishuOpenID = actor.OpenID // 画像只属于它的主人，不接受页面提交的归属
	if strings.TrimSpace(merged.DeveloperName) == "" {
		merged.DeveloperName = actor.Name
	}
	if err := s.accountStore.SaveDevProfile(actor.OpenID, &merged); err != nil {
		return model.DeveloperProfile{}, fmt.Errorf("保存个人开发机与 Git 信息失败: %w", err)
	}
	return merged, nil
}

func (s *WorkbenchService) GetProjectDevProfile(openID string) model.DeveloperProfile {
	if p := s.store.GetProjectDevProfile(openID); p != nil {
		p.NormalizeRepos()
		return *p
	}
	if s.projectID == "" {
		return s.GetDevProfile(openID)
	}
	return model.DeveloperProfile{Server: model.ServerProfile{Port: 22}}
}

func (s *WorkbenchService) SaveProjectDevProfile(actor Actor, req model.DeveloperProfile) (model.DeveloperProfile, error) {
	if actor.OpenID == "" {
		return model.DeveloperProfile{}, ErrNoActor
	}
	if s.projectID == "" {
		saved, err := s.SaveDevProfile(actor, req)
		if err == nil && s.store.GetProjectDevProfile(actor.OpenID) != nil {
			_ = s.store.SaveProjectDevProfile(actor.OpenID, nil)
		}
		return saved, err
	}
	if req.ConnectionNotes != nil && len(*req.ConnectionNotes) > maxConnectionNotesBytes {
		return model.DeveloperProfile{}, ErrConnectionNotesTooLong
	}
	if err := model.ValidateServerCredentials(req.Server.Credentials); err != nil {
		return model.DeveloperProfile{}, err
	}
	old := s.GetProjectDevProfile(actor.OpenID)
	next := config.MergeDeveloperProfile(old, req)
	next.FeishuOpenID = actor.OpenID
	if strings.TrimSpace(req.DeveloperName) == "-" {
		next.DeveloperName = ""
	}
	if strings.TrimSpace(req.Server.Host) == "-" {
		next.Server = model.ServerProfile{}
	}
	if err := s.store.SaveProjectDevProfile(actor.OpenID, &next); err != nil {
		return model.DeveloperProfile{}, err
	}
	return next, nil
}

func (s *WorkbenchService) effectiveDevProfile(openID string) model.DeveloperProfile {
	dev, _ := s.EffectiveDevEnvironment(openID)
	return dev
}

// EffectiveDevEnvironment resolves the profile and identifies which settings supply the host and repositories.
func (s *WorkbenchService) EffectiveDevEnvironment(openID string) (model.DeveloperProfile, string) {
	var dev model.DeveloperProfile
	if s.projectID == "" {
		dev = s.GetDevProfile(openID)
	}
	if p := s.store.GetProjectDevProfile(openID); p != nil {
		project := *p
		project.NormalizeRepos()
		if project.Server.Host != "" {
			dev.Server = project.Server
		}
		if project.Repos != nil {
			dev.Repos, dev.Git = project.Repos, project.Git
		}
		if project.DeveloperName != "" {
			dev.DeveloperName = project.DeveloperName
		}
		if project.ConnectionNotes != nil {
			dev.ConnectionNotes = project.ConnectionNotes
		}
		if project.ParentField != "" {
			dev.ParentField = project.ParentField
		}
	}
	personal := strings.TrimSpace(dev.Server.Host) != "" || len(dev.Repos) > 0
	public := false
	if p := s.GetProject(s.projectID); p != nil {
		if strings.TrimSpace(dev.Server.Host) == "" && strings.TrimSpace(p.ServerHost) != "" {
			dev.Server.Host = p.ServerHost
			public = true
		}
		if len(dev.Repos) == 0 && strings.TrimSpace(p.RepoURL) != "" {
			dev.Repos = []model.GitProfile{{ID: "project", Name: p.Name, RepoURL: p.RepoURL, Default: true}}
			dev.NormalizeRepos()
			public = true
		}
	}
	switch {
	case personal && public:
		return dev, "mixed"
	case personal:
		return dev, "personal"
	case public:
		return dev, "public"
	default:
		return dev, ""
	}
}

func (s *WorkbenchService) EffectiveDevProfile(openID string) model.DeveloperProfile {
	return s.effectiveDevProfile(openID)
}

func (s *WorkbenchService) FilterName(actor Actor) string {
	if label := strings.TrimSpace(s.effectiveDevProfile(actor.OpenID).DeveloperName); label != "" {
		return label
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
