package service

import (
	"errors"
	"log"
	"strconv"
	"strings"

	"ibpc-workbench/feishu"
)

const appProjectCacheRootKey = "__app_project_cache_root__"

// ErrProjectDriveCacheOffline indicates app Drive mirroring is unavailable in offline mock mode.
var ErrProjectDriveCacheOffline = errors.New("离线模拟模式下无法转存飞书云盘")

type driveUploadCall struct {
	done chan struct{}
	url  string
	err  error
}

func (s *WorkbenchService) rootOrSelf() *WorkbenchService {
	if s.rootService != nil {
		return s.rootService
	}
	return s
}

func (s *WorkbenchService) activeProjectID() string {
	if strings.TrimSpace(s.projectID) != "" {
		return s.projectID
	}
	return "default"
}

func sanitizeDriveFolderName(name, fallback string) string {
	name = strings.TrimSpace(name)
	if name != "" {
		var b strings.Builder
		for _, r := range name {
			if r < 0x20 || r == '/' || r == '\\' {
				b.WriteByte('-')
				continue
			}
			b.WriteRune(r)
		}
		name = strings.TrimSpace(b.String())
	}
	if name == "" {
		name = strings.TrimSpace(fallback)
	}
	if name == "" {
		name = "默认项目"
	}
	return clipRunes(name, 80)
}

func (s *WorkbenchService) projectGroupChatID(projGroupChatID string) string {
	if cid := strings.TrimSpace(projGroupChatID); cid != "" {
		return cid
	}
	if s.activeProjectID() == "default" {
		return strings.TrimSpace(s.cfg.Snapshot().Feishu.GroupChatID)
	}
	return ""
}

func (s *WorkbenchService) ensureDriveFolderViewer(folderToken, chatID, fallbackOpenID string) {
	if s.imService == nil || folderToken == "" {
		return
	}
	root := s.rootOrSelf()
	memberType, memberID := "", ""
	if cid := strings.TrimSpace(chatID); cid != "" {
		memberType, memberID = "openchat", cid
	} else if oid := strings.TrimSpace(fallbackOpenID); oid != "" {
		memberType, memberID = "openid", oid
	} else {
		return
	}
	grantKey := folderToken + "|" + memberType + ":" + memberID
	root.driveCacheMu.Lock()
	granted := root.driveCacheGranted[grantKey]
	root.driveCacheMu.Unlock()
	if granted {
		return
	}

	var err error
	if memberType == "openchat" {
		err = s.imService.GrantAppDriveFolderChatView(folderToken, memberID)
	} else {
		err = s.imService.GrantAppDriveFolderUserView(folderToken, memberID)
	}
	if err != nil {
		log.Printf("⚠️ 授权项目缓存目录查看权限失败 (folder=%s, %s=%s): %v", folderToken, memberType, memberID, err)
		return
	}
	root.driveCacheMu.Lock()
	if root.driveCacheGranted == nil {
		root.driveCacheGranted = make(map[string]bool)
	}
	root.driveCacheGranted[grantKey] = true
	root.driveCacheMu.Unlock()
}

// EnsureProjectDriveCacheFolder creates/reuses `AI开发工作台-项目缓存/<项目名 (项目 ID)>` inside the app Drive space
// and grants view access to the project's Feishu group chat automatically.
func (s *WorkbenchService) EnsureProjectDriveCacheFolder() (string, string, error) {
	if s.cfg.Snapshot().Server.Mock {
		return "", "", ErrProjectDriveCacheOffline
	}
	if s.imService == nil {
		return "", "", errors.New("飞书服务未初始化")
	}
	projToken, projURL, chatID, err := s.ensureProjectDriveCacheFolderLocked()
	if err != nil {
		return "", "", err
	}
	s.ensureDriveFolderViewer(projToken, chatID, "")
	return projToken, projURL, nil
}

func (s *WorkbenchService) ensureProjectDriveCacheFolderLocked() (string, string, string, error) {
	root := s.rootOrSelf()
	root.driveCacheMu.Lock()
	defer root.driveCacheMu.Unlock()

	projID := s.activeProjectID()
	proj := s.projectStore.GetProject(projID)
	if proj == nil {
		return "", "", "", errors.New("项目不存在")
	}
	chatID := s.projectGroupChatID(proj.GroupChatID)

	if tok := strings.TrimSpace(proj.DriveCacheFolderToken); tok != "" && proj.DriveCacheProjectID == projID {
		return tok, strings.TrimSpace(proj.DriveCacheFolderURL), chatID, nil
	}

	rootToken := strings.TrimSpace(s.accountStore.GetDriveCacheFolder(appProjectCacheRootKey))
	if rootToken == "" {
		appRoot, err := s.imService.GetAppDriveRootFolderToken()
		if err != nil {
			return "", "", "", err
		}
		rt, _, err := s.imService.EnsureAppDriveFolder(appRoot, feishu.ProjectCacheRootFolderName)
		if err != nil {
			return "", "", "", err
		}
		rootToken = rt
		if err := s.accountStore.SetDriveCacheFolder(appProjectCacheRootKey, rootToken); err != nil {
			log.Printf("⚠️ 保存应用云盘缓存根目录失败: %v", err)
		}
	}

	// Only reuse a token saved after creating a folder for this immutable project ID.
	folderName := sanitizeDriveFolderName(proj.Name, proj.ID) + " (" + sanitizeDriveFolderName(projID, "") + ")"
	projToken, projURL, err := s.imService.CreateAppDriveFolder(rootToken, folderName)
	if err != nil && !errors.Is(err, feishu.ErrDrivePermission) {
		// 根目录若在飞书侧被手工删掉，清缓存后重建一次根目录
		appRoot, rootErr := s.imService.GetAppDriveRootFolderToken()
		if rootErr == nil {
			if rt, _, eErr := s.imService.EnsureAppDriveFolder(appRoot, feishu.ProjectCacheRootFolderName); eErr == nil && rt != "" {
				rootToken = rt
				_ = s.accountStore.SetDriveCacheFolder(appProjectCacheRootKey, rootToken)
				projToken, projURL, err = s.imService.CreateAppDriveFolder(rootToken, folderName)
			}
		}
	}
	if err != nil {
		return "", "", "", err
	}
	if err := s.projectStore.SetProjectDriveCacheFolder(proj.ID, projToken, projURL); err != nil {
		return "", "", "", err
	}
	return projToken, projURL, chatID, nil
}

// UploadToProjectDriveCache uploads a file into the project's single shared Feishu app-space cache folder.
func (s *WorkbenchService) UploadToProjectDriveCache(openID string, f UploadFile) (string, error) {
	folderToken, _, err := s.EnsureProjectDriveCacheFolder()
	if err != nil {
		return "", err
	}
	proj := s.projectStore.GetProject(s.activeProjectID())
	chatID := ""
	if proj != nil {
		chatID = s.projectGroupChatID(proj.GroupChatID)
	}
	if chatID == "" && openID != "" {
		s.ensureDriveFolderViewer(folderToken, "", openID)
	}

	fileToken, err := s.imService.UploadAppDriveFile(folderToken, f.Name, f.Data)
	if err != nil && !errors.Is(err, feishu.ErrDrivePermission) && !feishu.IsMissingScopeError(err) &&
		!errors.Is(err, feishu.ErrUploadTooLarge) && !errors.Is(err, feishu.ErrUserAuthRequired) && !errors.Is(err, feishu.ErrUserAuthExpired) {
		// 文件夹若在飞书侧被删掉，清空记录并重新建目录再传一次
		if clearErr := s.projectStore.SetProjectDriveCacheFolder(s.activeProjectID(), "", ""); clearErr == nil {
			if nextFolder, _, eErr := s.EnsureProjectDriveCacheFolder(); eErr == nil && nextFolder != "" {
				fileToken, err = s.imService.UploadAppDriveFile(nextFolder, f.Name, f.Data)
			}
		}
	}
	if err != nil {
		return "", err
	}
	return s.imService.AppDriveMetaURL(fileToken, "file")
}

func (s *WorkbenchService) runDriveUploadOnce(cacheKey string, uploadFn func() (string, error)) (string, error) {
	// Both persisted mirrors and in-flight uploads must belong to this project.
	cacheKey = "project:" + strconv.Quote(s.activeProjectID()) + ":" + cacheKey
	if cached := s.store.GetFileDriveURL(cacheKey); cached != "" {
		return cached, nil
	}
	root := s.rootOrSelf()
	root.driveUploadFlightMu.Lock()
	if root.driveUploadFlights == nil {
		root.driveUploadFlights = make(map[string]*driveUploadCall)
	}
	if call, ok := root.driveUploadFlights[cacheKey]; ok {
		root.driveUploadFlightMu.Unlock()
		<-call.done
		return call.url, call.err
	}
	call := &driveUploadCall{done: make(chan struct{})}
	root.driveUploadFlights[cacheKey] = call
	root.driveUploadFlightMu.Unlock()

	defer func() {
		close(call.done)
		root.driveUploadFlightMu.Lock()
		delete(root.driveUploadFlights, cacheKey)
		root.driveUploadFlightMu.Unlock()
	}()

	if cached := s.store.GetFileDriveURL(cacheKey); cached != "" {
		call.url = cached
		return cached, nil
	}
	u, err := uploadFn()
	if err != nil {
		call.err = err
		return "", err
	}
	if err := s.store.SetFileDriveURL(cacheKey, u); err != nil {
		log.Printf("⚠️ 保存文件云盘链接缓存失败 (%s): %v", cacheKey, err)
	}
	call.url = u
	return u, nil
}

// ResolveMessageFileFeishuURL verifies conversation file access and lazily mirrors the attachment
// into the project's shared Feishu app Drive cache folder, returning its native Feishu view URL.
func (s *WorkbenchService) ResolveMessageFileFeishuURL(openID, convID, msgID, key, filename string) (string, error) {
	if err := s.validateMessageResource(convID, msgID, key, feishu.ResTypeFile); err != nil {
		return "", err
	}
	if s.cfg.Snapshot().Server.Mock {
		return "", ErrProjectDriveCacheOffline
	}
	cacheKey := "im:" + msgID + ":" + key
	return s.runDriveUploadOnce(cacheKey, func() (string, error) {
		res, err := s.GetMessageResource(openID, convID, msgID, key, feishu.ResTypeFile)
		if err != nil {
			return "", err
		}
		name := strings.TrimSpace(filename)
		if name == "" {
			name = key
		}
		return s.UploadToProjectDriveCache(openID, UploadFile{Name: name, Data: res.Data})
	})
}

// ResolveProjectBackgroundFeishuURL lazily mirrors a project background document into the project's
// shared Feishu app Drive cache folder so members can preview Office/PDF documents natively in Feishu.
func (s *WorkbenchService) ResolveProjectBackgroundFeishuURL(openID, bgID string) (string, error) {
	meta, res, err := s.ProjectBackgroundFile(bgID)
	if err != nil {
		return "", err
	}
	if s.cfg.Snapshot().Server.Mock {
		return "", ErrProjectDriveCacheOffline
	}
	cacheKey := "bg:" + bgID
	return s.runDriveUploadOnce(cacheKey, func() (string, error) {
		return s.UploadToProjectDriveCache(openID, UploadFile{Name: meta.Name, Data: res.Data})
	})
}
