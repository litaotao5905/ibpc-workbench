package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/piagent"
	"ibpc-workbench/storage"
)

// ErrWritebackFailed 回写飞书多维表格失败（调用方可用 errors.Is 判断）。
// 旧 UpdateTaskStatus：本地已更新、仅回写失败（按「警告」处理）；UpdateTaskStatusOption：回写失败时本地未修改。
var ErrWritebackFailed = errors.New("回写多维表格失败")

// ErrTaskNotFound 要绑定的开发项不存在。
var ErrTaskNotFound = errors.New("开发项不存在")

// authKeepInterval 个人授权后台续期检查间隔
const authKeepInterval = 5 * time.Minute

const (
	// topicSyncInterval 群话题列表同步节流间隔（只拿根消息列表发现新话题，不拉话题内容）
	topicSyncInterval = 60 * time.Second
	// threadFetchInterval 单个会话同步飞书话题消息的节流间隔。
	// 已有本地游标时只增量拉一页（最多 50 条）；冷缓存才在后台补全量。
	threadFetchInterval = 2 * time.Second
	// newCheckInterval 其他会话「有无新消息」低频检查间隔
	newCheckInterval = 30 * time.Second
	// newCheckMaxConvs 每轮最多检查的最近活跃会话数（按 LastMessageAt 倒序）
	newCheckMaxConvs = 30
	// newCheckSkipRecent 最近这段时间内同步过话题消息的会话（即当前打开的会话）不参与新消息检查
	newCheckSkipRecent = 30 * time.Second
	// bitableRefreshInterval 开发清单距上次飞书同步超过该间隔时，打开页面才会在后台再拉一次。
	// 手动「刷新多维表格」不受此间隔限制。
	bitableRefreshInterval = 60 * time.Second
)

// bitableRefreshLead 后台同步先让出令牌锁，让同一次打开页面的会话列表先完成，未读标记不排在整表拉取后面。
var bitableRefreshLead = time.Second

// errActorLockBusy 后台任务没能拿到飞书令牌锁：跳过本轮，不算错误。
var errActorLockBusy = errors.New("飞书令牌锁正忙，本轮跳过")

type WorkbenchService struct {
	cfg             *config.AppConfig
	store           *storage.Store
	accountStore    *storage.Store
	projectID       string
	projectMu       sync.Mutex
	projectServices map[string]*WorkbenchService
	rootService     *WorkbenchService
	projectStore    *storage.ProjectStore
	workspaceCache  *storage.WorkspaceCacheStore
	workspaceSync   workspaceSync
	chatMembers     chatMemberState
	memoryState     workbenchMemoryState
	personCache     personCacheState
	senderProfiles  senderProfileState
	client          *feishu.Client
	bitableService  *feishu.BitableService
	imService       *feishu.IMService
	driveSecure     *feishu.DriveSecureService
	simulator       *feishu.Simulator

	projectChatSaveMu sync.Mutex
	commChats         sync.Map // chat ID → *commChatCache (root service)

	// createDevDoc 创建个人凭据私密云文档（默认 driveSecure.CreateEncryptedDevEnvDoc；测试可替换以避免依赖真实飞书）
	createDevDoc func(task *model.Task, dev *model.DeveloperProfile) (*feishu.SecureDocResult, error)
	updateDevDoc func(token, url, owner string, dev *model.DeveloperProfile) (*feishu.SecureDocResult, error)
	// deleteDevDoc 删除旧的私密云文档（默认 driveSecure.DeleteDoc；测试可替换）
	deleteDevDoc func(token string) error
	// devDocMu 串行化「检查复用/新建/保存」凭据文档，避免并发发起时重复新建
	devDocMu sync.Mutex

	events workbenchEvents

	// 群话题同步：节流 + 单飞。收到新根话题时标记列表待刷新。
	topicMu      sync.Mutex
	topicDirty   bool
	topicRunning bool
	topicLastRun time.Time
	topicLastErr error

	// 会话消息拉取：按会话 4 秒节流 + 单飞
	threadMu      sync.Mutex
	threadLastRun map[string]time.Time
	threadRunning map[string]bool
	threadMissing map[[2]string]time.Time

	// 其他会话新消息检查：30 秒节流 + 单飞，后台 goroutine 执行，不阻塞会话列表接口
	newCheckMu      sync.Mutex
	newCheckRunning bool
	newCheckLastRun time.Time
	// fetchThreadLatest 取话题最新一条消息（默认 imService.FetchThreadLatest；测试可替换）
	fetchThreadLatest func(threadID string) (string, time.Time, error)
	// fetchThreadMessages 冷缓存时拉取话题全量（默认 imService.FetchThreadMessages；测试可替换）
	fetchThreadMessages func(threadID, rootMessageID string) ([]*model.Message, error)
	// fetchThreadIncremental 已有游标时只拉一页增量，最多 50 条（默认 imService.FetchThreadIncremental；测试可替换）
	fetchThreadIncremental func(threadID, rootMessageID string, since time.Time, includeRoot bool) ([]*model.Message, error)
	// fetchGroupTopics 拉取群话题列表（默认 imService.FetchGroupTopics；测试可替换。为 nil 时 mock 模式不访问飞书）
	fetchGroupTopics func(chatID string) ([]*feishu.FeishuTopic, error)
	// downloadResource 以本人身份下载消息图片/文件（默认 imService.DownloadMessageResource；测试可替换）
	downloadResource func(msgID, key, typ string) ([]byte, string, error)

	fieldsFn func() []model.BitableField // 非空时替代 GetBitableFields（测试用）

	// actorMu 串行化「当前飞书个人令牌」的切换。多用户各自的 user_access_token 存在 store 里，
	// 请求与后台续期在这把锁内把 client 切到对应用户，避免并发覆盖。
	actorMu *sync.Mutex
	// actorOpenID 当前 WithActor 装载的 open_id。仅在持有 actorMu 时读写。
	actorOpenID string
	// actorClients 缓存按 open_id 隔离的轻量级客户端，供只读权限核验并发请求飞书，避免全局排队。
	actorClientsMu sync.Mutex
	actorClients   map[string]*feishu.Client

	// 开发清单后台同步：页面读本地缓存立刻返回；单飞 + 间隔，避免每次刷新都打满多维表格。
	bitableMu      sync.Mutex
	bitableRunning bool
	bitableLastRun time.Time
	bitableGen     uint64
	// bitableLastFullOK 最近一次全量同步成功完成的时间（手动刷新排队期间若已有全量同步完成，直接复用）
	bitableLastFullOK time.Time

	// taskRowMu 串行化「开发任务」表同步（改绑定后的即时推送与全量同步）；taskTableLastErr 上次的错误（同一错误只记一次日志）
	taskRowMu        sync.Mutex
	taskTableLastErr string

	// 可配置清单同步（见 lists.go）；listFetchFn / listWriteFn / wikiResolveFn 非空时替代真实读写（测试用）
	listInitOnce          sync.Once
	listAttachmentUploads map[string]*listAttachmentUpload // protected by actorMu
	listSync              *listSyncState
	// Per-user Feishu verified snapshots are never shared across users or projects.
	viewerMu            sync.Mutex
	viewerDiskMu        sync.Mutex
	viewerScopes        map[viewerScopeKey]viewerScopeEntry
	viewerLoads         map[viewerScopeKey]*viewerScopeCall
	viewerListVisible   map[viewerScopeKey]viewerListVisEntry
	viewerListLoads     map[viewerScopeKey]*viewerScopeCall
	viewerScopeEpoch    map[viewerScopeKey]uint64
	viewerScopeDenied   map[viewerScopeKey]time.Time
	viewerAlertSent     map[viewerScopeKey]time.Time
	viewerAlertFn       func(openID, message string) error // replaceable in tests
	listFetchFn         func(def model.ListDef, openID string) ([]model.ListField, []model.ListRecord, error)
	listWriteFn         func(appToken, tableID, recordID string, fields map[string]interface{}) error
	wikiResolveFn       func(node, openID string) (string, error)
	piAgent             *piagent.Runner
	proxyMu             sync.Mutex
	aiHTTPOnce          sync.Once
	aiHTTP              *http.Client
	proxyTestHTTP       *http.Client
	ticketSearch        ticketSearchState
	driveCacheMu        sync.Mutex
	driveCacheGranted   map[string]bool
	driveUploadFlightMu sync.Mutex
	driveUploadFlights  map[string]*driveUploadCall
}

func NewWorkbenchService(cfg *config.AppConfig, store *storage.Store) *WorkbenchService {
	projects := storage.NewProjectStore(cfg.Snapshot().Server.DataDir)
	return NewWorkbenchServiceWithProjects(cfg, store, projects)
}

func NewWorkbenchServiceWithProjects(cfg *config.AppConfig, store *storage.Store, projects *storage.ProjectStore) *WorkbenchService {
	client := feishu.NewClient(cfg)
	client.SetProxyFunc(dynamicProxy(store, false))
	// 载入持久化的飞书个人身份凭据
	if userAuth := store.GetUserAuth(); userAuth != nil && (userAuth.AccessToken != "" || userAuth.RefreshToken != "") {
		// access_token 为空但 refresh_token 还在时（旧版刷新 bug 遗留），交给 client 首次请求时自动刷新
		client.SetUserAuth(userAuth)
		log.Printf("🔑 已加载飞书个人身份凭据: %s (auth_type=%s)", userAuth.Name, userAuth.AuthType)
	}
	// 令牌自动刷新后落盘，避免重启后仍使用过期凭据
	client.SetAuthPersistHook(func(a *model.FeishuUserAuth) {
		if a == nil {
			return
		}
		if err := store.SaveRefreshedUserAuth(a); err != nil {
			log.Printf("⚠️ 刷新后的飞书个人授权落盘失败: %v", err)
		}
	})
	return newWorkbenchService(cfg, store, store, projects, "", client, &sync.Mutex{})
}

func newWorkbenchService(cfg *config.AppConfig, store, accounts *storage.Store, projects *storage.ProjectStore, projectID string, client *feishu.Client, actorMu *sync.Mutex) *WorkbenchService {
	snap := cfg.Snapshot()
	cleanupMediaCache(snap.Server.DataDir)
	// 本地 Fields 状态列名与多维表格配置保持一致

	// 演示种子数据只在 mock/离线模式下灌入
	if snap.Server.Mock && projectID == "" {
		if err := store.SeedDemoDataIfEmpty(); err != nil {
			log.Printf("⚠️ 灌入演示种子数据失败: %v", err)
		}
	}

	bitableSvc := feishu.NewBitableService(client, cfg)
	imSvc := feishu.NewIMService(client, cfg)
	driveSecureSvc := feishu.NewDriveSecureService(client, cfg)
	sim := feishu.NewSimulator()

	workspaceCache, err := storage.NewWorkspaceCacheStore(snap.Server.DataDir)
	if err != nil {
		log.Printf("读取工作区目录缓存失败: %v", err)
	}
	svc := &WorkbenchService{
		workspaceCache: workspaceCache,
		workspaceSync: workspaceSync{
			pending:  make(map[storage.WorkspaceDirectory]*workspaceLoad),
			failures: make(map[storage.WorkspaceDirectory]workspaceLoadError),
			visited:  make(map[storage.WorkspaceDirectory]time.Time),
		},
		cfg:            cfg,
		store:          store,
		accountStore:   accounts,
		projectID:      projectID,
		projectStore:   projects,
		actorMu:        actorMu,
		client:         client,
		bitableService: bitableSvc,
		imService:      imSvc,
		driveSecure:    driveSecureSvc,
		simulator:      sim,
		createDevDoc:   driveSecureSvc.CreateEncryptedDevEnvDoc,
		updateDevDoc:   driveSecureSvc.UpdateDevEnvDoc,
		deleteDevDoc:   driveSecureSvc.DeleteDoc,
		threadLastRun:  make(map[string]time.Time),
		threadRunning:  make(map[string]bool),
		threadMissing:  make(map[[2]string]time.Time),

		fetchThreadLatest:      imSvc.FetchThreadLatest,
		fetchThreadMessages:    imSvc.FetchThreadMessages,
		fetchThreadIncremental: imSvc.FetchThreadIncremental,
		downloadResource:       imSvc.DownloadMessageResource,
	}
	imSvc.SetUserLookup(svc.lookupSender)

	if err := svc.ensureDevelopmentList(); err != nil {
		log.Printf("注册项目开发数据源失败：%v", err)
	}
	if projectID == "" {
		svc.migrateProjectsUniformRules()
		svc.warnLegacyDeveloperConfig()
		if !testing.Testing() && os.Getenv("PI_AGENT_DISABLE") == "" && piagent.Available() {
			if err := svc.InitPiAgent(snap.Server.DataDir); err != nil {
				log.Printf("⚠️ Pi Agent 初始化失败（将回退基础接口）: %v", err)
			} else {
				log.Printf("🤖 Pi Agent 引擎已就绪")
			}
		}
	}
	return svc
}

// StartAuthKeeper 启动后台个人授权续期：启动时立即执行一次，之后每 5 分钟调用一次 KeepUserAuthFresh，ctx 取消后退出。
// 飞书规定授权满 365 天须重新授权，这是续期上限；未授权时不刷屏，只在错误内容变化时记录一次日志（不打印令牌）。
func (s *WorkbenchService) StartAuthKeeper(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(authKeepInterval)
		defer ticker.Stop()
		lastErrMsg := ""
		for {
			if err := s.KeepPersonalAuthsFresh(); err != nil {
				if msg := err.Error(); msg != lastErrMsg {
					lastErrMsg = msg
					if errors.Is(err, feishu.ErrUserAuthRequired) {
						log.Printf("ℹ️ 个人授权续期跳过: 尚未完成飞书个人授权")
					} else {
						log.Printf("⚠️ 个人授权自动续期失败: %v", err)
					}
				}
			} else if lastErrMsg != "" {
				lastErrMsg = ""
				log.Printf("✅ 个人授权自动续期已恢复正常")
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// AuthInfo 个人授权有效期信息（透传 feishu.Client）
func (s *WorkbenchService) AuthInfo() feishu.AuthInfo {
	return s.client.AuthInfo()
}

// AuthInfoFor 读取指定成员个人授权的当前状态（只读本地存储，不抢占 actorMu）。
func (s *WorkbenchService) AuthInfoFor(openID string) feishu.AuthInfo {
	return s.client.AuthInfoFor(s.UserAuthFor(openID))
}

// UserAuthFor 读取指定成员的飞书个人授权快照（只读本地存储，不抢占 actorMu）。
func (s *WorkbenchService) UserAuthFor(openID string) *model.FeishuUserAuth {
	if openID == "" {
		return nil
	}
	return s.personalAuth(openID)
}

// isOffline mock 模式或飞书应用/群未配置时视为离线：只有离线时才使用本地模拟器生成呆呆鸟回复
func bitableOffline(snap *config.AppConfig) bool {
	return snap.Server.Mock || strings.TrimSpace(snap.Feishu.AppID) == "" || !bitableConfigured(snap)
}

func isOffline(snap *config.AppConfig) bool {
	return snap.Server.Mock || strings.TrimSpace(snap.Feishu.AppID) == "" || strings.TrimSpace(snap.Feishu.GroupChatID) == ""
}

// bitableConfigured 多维表格是否已配置为可访问的真实表
func bitableConfigured(snap *config.AppConfig) bool {
	return snap.Bitable.AppToken != "" && snap.Bitable.TableID != "" && !strings.HasPrefix(snap.Bitable.AppToken, "bascnAbCd")
}

// NeedsReauth 个人授权是否已失效、需要用户重新授权（透传 feishu.Client）
func (s *WorkbenchService) NeedsReauth() bool {
	return s.client.UserAuthNeedsReauth()
}

// GetConversation 获取单个会话（副本），不存在返回 nil
func (s *WorkbenchService) GetConversation(convID string) *model.Conversation {
	return s.store.GetConversationByID(convID)
}

// GetConversationSnapshot 获取某会话发起时的关联条目 JSON 快照（只读本地存证）
func (s *WorkbenchService) GetConversationSnapshot(convID, openID string, systemAdmin bool) (*model.ConversationSnapshot, error) {
	if s.store.GetConversationByID(convID) == nil {
		return nil, storage.ErrConversationNotFound
	}
	snap := s.store.GetConversationSnapshot(convID)
	if snap == nil || s.ViewerScopeMockMode() {
		return snap, nil
	}
	return s.filterConversationSnapshot(snap, openID, systemAdmin)
}

// ForceStartupSync 服务启动时强制刷新多维表格字段定义与任务记录
func (s *WorkbenchService) ForceStartupSync() {
	if !s.cfg.Snapshot().Bitable.Enabled {
		return
	}
	if !s.markBitableRunning() {
		log.Printf("开发清单同步已在进行或刚完成，跳过启动重复同步")
		return
	}
	defer s.finishBitableSync()
	s.actorMu.Lock()
	defer s.actorMu.Unlock()
	s.activateLocked(model.SeedAdminOpenID)
	log.Printf("🔄 服务启动自检: 正在强制从飞书多维表格同步最新列定义与开发项...")
	count, err := s.SyncFromBitable(false, true)
	if err != nil {
		log.Printf("⚠️ 启动强制同步未完成 (继续使用本地缓存): %v", err)
	} else {
		log.Printf("✅ 启动自检完成: 成功加载 %d 项开发任务并更新动态列结构", count)
	}
}

// SyncFromBitable 开发清单所在多维表格的周期同步：通讯录成员与头像、字段定义、开发清单（走通用清单同步），
// 全量时顺带与「开发任务」表双向同步会话绑定。调用方须持有 actorMu。返回开发清单本地条目数。
func (s *WorkbenchService) SyncFromBitable(onlyMine bool, forceRefresh bool) (int, error) {
	snap := s.cfg.Snapshot()
	devCount := func() int { return len(s.store.GetListCache(model.DevListID).Records) }
	if s.projectID != "" && !bitableConfigured(&snap) {
		return devCount(), nil
	}
	if !snap.Bitable.Enabled {
		return devCount(), nil
	}
	defer s.noteBitableSynced()

	// 0. 同步通讯录成员信息与真实头像
	if members, err := s.bitableService.FetchProjectMembers(); err == nil && len(members) > 0 {
		if saveErr := s.store.SaveProjectMembers(members); saveErr != nil {
			log.Printf("⚠️ 保存项目通讯录成员失败: %v", saveErr)
		} else {
			log.Printf("👥 成功同步项目通讯录成员 %d 位及其飞书头像", len(members))
		}
	}

	if snap.Server.Mock || !bitableConfigured(&snap) {
		if snap.Server.Mock && s.projectID == "" {
			if seedErr := s.store.SeedDemoDataIfEmpty(); seedErr != nil {
				log.Printf("⚠️ 灌入演示种子数据失败: %v", seedErr)
			}
			if err := s.ensureDevelopmentList(); err != nil {
				log.Printf("⚠️ 创建开发清单失败: %v", err)
			}
		}
		return devCount(), nil
	}

	// 1. 开发清单：与其他清单同一套拉取与落盘（远端 0 条而本地非空时不覆盖）
	if err := s.ensureDevelopmentList(); err != nil {
		return 0, err
	}
	def := s.store.GetListDef(model.DevListID)
	prev := s.store.GetListCache(def.ID)
	rev, changed, fields, records, err := s.bitableService.FetchGenericTableIncremental(def.AppToken, def.TableID, def.ViewID, prev)
	if err != nil {
		_ = s.store.SaveListError(def.ID, err.Error(), time.Now())
		return 0, fmt.Errorf("拉取多维表格失败: %w", err)
	}
	if len(records) == 0 && devCount() > 0 {
		return 0, errors.New("远端返回 0 条开发项，已保留本地数据（可能是权限或视图过滤导致）")
	}
	now := time.Now()
	if !changed {
		if err := s.store.TouchListSynced(def.ID, rev, now); err != nil {
			return 0, fmt.Errorf("刷新开发清单同步时间失败: %w", err)
		}
	} else if err := s.store.SaveListSyncResult(def.ID, rev, fields, records, now); err != nil {
		return 0, fmt.Errorf("保存开发清单失败: %w", err)
	}

	if !onlyMine {
		// 顺带与「开发任务」表双向同步会话绑定（批量读写，失败只记日志，不影响开发清单同步结果）
		s.syncTaskTable()
		s.bitableMu.Lock()
		s.bitableLastFullOK = time.Now()
		s.bitableMu.Unlock()
	}
	return len(records), nil
}

func (s *WorkbenchService) bitableFields() []model.BitableField {
	if s.fieldsFn != nil {
		return s.fieldsFn()
	}
	return s.GetBitableFields()
}

// GetBitableFields 获取多维表格的动态列结构元数据。
// 在线时只读内存或本地库里的缓存，不在页面请求里打飞书；飞书字段由同步（启动、后台、手动刷新）写入。
func (s *WorkbenchService) GetBitableFields() []model.BitableField {
	snap := s.cfg.Snapshot()
	if snap.Server.Mock {
		// 模拟模式下如果本地已存过真实字段定义（演示/联调数据），优先用它
		if stored := s.store.GetBitableFields(); len(stored) > 0 && stored[0].FieldID != "" {
			return stored
		}
	}
	if snap.Server.Mock || !bitableConfigured(&snap) {
		fields, err := s.bitableService.FetchTableFields(false)
		if err == nil && len(fields) > 0 {
			return fields
		}
	}
	if fields := s.bitableService.CachedFields(); len(fields) > 0 {
		return fields
	}
	return s.store.GetBitableFields()
}

func (s *WorkbenchService) triggerBitableRefresh() bool {
	snap := s.cfg.Snapshot()
	if !snap.Bitable.Enabled || snap.Server.Mock || !bitableConfigured(&snap) {
		return false
	}
	if !s.markBitableRunning() {
		return s.bitableSyncInFlight()
	}
	go s.runBitableRefresh(s.bitableGeneration())
	return true
}

func (s *WorkbenchService) runBitableRefresh(gen uint64) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("⚠️ 后台刷新开发清单异常: %v", r)
		}
		s.finishBitableSync()
	}()
	// 先让同一次页面打开把会话列表请求发出去，未读标记不必等整张多维表格。
	if bitableRefreshLead > 0 {
		time.Sleep(bitableRefreshLead)
	}
	if s.bitableGeneration() != gen {
		return
	}
	log.Printf("🔄 后台刷新开发清单（页面先显示本地缓存）")
	if !s.actorMu.TryLock() {
		// 后台任务不排队等锁：锁被别人占着就跳过本轮，下个周期或下次页面打开再来，
		// 否则一串后台同步会越积越多，把页面请求与登录一起拖慢。
		log.Printf("ℹ️ 后台刷新开发清单跳过本轮：飞书令牌锁被其他同步占用")
		return
	}
	defer s.actorMu.Unlock()
	s.activateLocked(model.SeedAdminOpenID)
	if _, err := s.SyncFromBitable(false, false); err != nil {
		log.Printf("⚠️ 后台刷新开发清单失败（页面仍使用本地缓存）: %v", err)
	}
}

func (s *WorkbenchService) noteDevelopmentRecordCreated() {
	s.bitableMu.Lock()
	s.bitableLastRun, s.bitableLastFullOK = time.Time{}, time.Time{}
	s.bitableMu.Unlock()
}

func (s *WorkbenchService) markBitableRunning() bool {
	s.bitableMu.Lock()
	defer s.bitableMu.Unlock()
	if s.bitableRunning {
		return false
	}
	if !s.bitableLastRun.IsZero() && time.Since(s.bitableLastRun) < bitableRefreshInterval {
		return false
	}
	s.bitableRunning = true
	return true
}

func (s *WorkbenchService) bitableSyncInFlight() bool {
	s.bitableMu.Lock()
	defer s.bitableMu.Unlock()
	return s.bitableRunning
}

func (s *WorkbenchService) bitableGeneration() uint64 {
	s.bitableMu.Lock()
	defer s.bitableMu.Unlock()
	return s.bitableGen
}

func (s *WorkbenchService) finishBitableSync() {
	s.bitableMu.Lock()
	s.bitableRunning = false
	s.bitableMu.Unlock()
}

func (s *WorkbenchService) noteBitableSynced() {
	s.bitableMu.Lock()
	s.bitableLastRun = time.Now()
	s.bitableGen++
	s.bitableMu.Unlock()
}

func (s *WorkbenchService) IsOffline() bool {
	snap := s.cfg.Snapshot()
	return bitableOffline(&snap)
}

// devDocMockMode 与 feishu.DriveSecureService 判断是否生成模拟文档的条件保持一致
func devDocMockMode(snap *config.AppConfig) bool {
	return snap.Server.Mock || strings.TrimSpace(snap.Feishu.AppID) == ""
}

// ensureDevDoc 获取登录人自己的凭据私密云文档：已存文档的凭据摘要相同（且同一模式）则直接复用，否则新建并保存。
// 内容只取登录人自己的画像；还没填写过则返回 ErrDevProfileEmpty，绝不会拿别人的画像去生成文档。
func (s *WorkbenchService) ensureDevDoc(actor Actor, task *model.Task, snap *config.AppConfig) (*feishu.SecureDocResult, error) {
	s.devDocMu.Lock()
	defer s.devDocMu.Unlock()

	dev := s.effectiveDevProfile(actor.OpenID)
	if dev.IsEmpty() {
		return nil, ErrDevProfileEmpty
	}
	hash := feishu.DevProfileHash(&dev)
	mock := devDocMockMode(snap)

	if rec := s.store.GetDevDoc(actor.OpenID); rec != nil && rec.Token != "" && rec.Mock == mock {
		if rec.Hash == hash {
			return &feishu.SecureDocResult{
				DocToken: rec.Token, DocURL: rec.URL, ContentHash: rec.Hash,
				Summary: "开发机与 Git 连接信息已写入私密文档（仅本人可见，复用已有文档）",
			}, nil
		}
		if rec.UserSelected {
			return nil, errors.New("开发机或 Git 配置已变化，请先到「个人中心 → 项目配置」更新私密云文档")
		}
	}

	doc, err := s.createDevDoc(task, &dev)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, errors.New("凭据文档创建结果为空")
	}
	if doc.ContentHash == "" {
		doc.ContentHash = hash
	}
	rec := &model.DevDocRecord{
		Token:       doc.DocToken,
		URL:         doc.DocURL,
		Hash:        doc.ContentHash,
		OwnerOpenID: actor.OpenID,
		Mock:        mock,
		CreatedAt:   time.Now(),
	}
	if err := s.store.SaveDevDoc(actor.OpenID, rec); err != nil {
		// 文档已建好，本次照常使用；只是下次无法复用
		log.Printf("⚠️ 保存凭据文档记录失败（下次将重新创建）: %v", err)
	}
	return doc, nil
}

// GetDevDocInfo 登录人自己当前保存的私密云文档（供页面展示），没有则 ok=false。看不到别人的。
func (s *WorkbenchService) GetDevDocInfo(openID string) (url string, createdAt time.Time, ok bool) {
	rec := s.store.GetDevDoc(openID)
	if rec == nil || rec.URL == "" {
		return "", time.Time{}, false
	}
	return rec.URL, rec.CreatedAt, true
}

// GetDevDocDisplay 页面展示用：优先本人当前保存的私密文档；没有记录时退回「最近一次附带连接信息发起的会话」所用文档（fromHistory=true）。
func (s *WorkbenchService) GetDevDocDisplay(openID string) (url string, createdAt time.Time, fromHistory, ok bool) {
	if u, t, found := s.GetDevDocInfo(openID); found {
		return u, t, false, true
	}
	if u, t, found := s.store.LatestDevDocFromConversations(openID); found {
		return u, t, true, true
	}
	return "", time.Time{}, false, false
}

// RotateDevDoc 按最新开发机/Git 配置立即重新生成登录人自己的私密云文档：新文档创建并保存成功后才成为有效版本，
// 随后尽力删除飞书上的旧文档（里面还留着旧凭据）；创建失败则保持旧记录不变并返回错误。
// 旧文档没能删掉时返回 warning（不算失败），由页面提示用户手动删除。只影响本人。
func (s *WorkbenchService) RotateDevDoc(openID string) (warning string, err error) {
	if strings.TrimSpace(openID) == "" {
		return "", ErrNoActor
	}
	s.devDocMu.Lock()
	defer s.devDocMu.Unlock()

	dev := s.effectiveDevProfile(openID)
	if dev.IsEmpty() {
		return "", ErrDevProfileEmpty
	}
	old := s.store.GetDevDoc(openID)
	snap := s.cfg.Snapshot()
	doc, err := s.createDevDoc(nil, &dev)
	if err != nil {
		return "", err
	}
	if doc == nil || doc.DocToken == "" {
		return "", errors.New("凭据文档创建结果为空")
	}
	hash := doc.ContentHash
	if hash == "" {
		hash = feishu.DevProfileHash(&dev)
	}
	rec := &model.DevDocRecord{
		Token:       doc.DocToken,
		URL:         doc.DocURL,
		Hash:        hash,
		OwnerOpenID: openID,
		Mock:        devDocMockMode(&snap),
		CreatedAt:   time.Now(),
	}
	if err := s.store.SaveDevDoc(openID, rec); err != nil {
		return "", err
	}
	if old == nil || old.Token == "" || old.Token == rec.Token || old.Mock || old.UserSelected || s.deleteDevDoc == nil {
		return "", nil
	}
	if delErr := s.deleteDevDoc(old.Token); delErr != nil {
		log.Printf("⚠️ 删除旧私密文档失败（需要手动删除）: %s: %v", old.URL, delErr)
		return "旧文档没能自动删除，里面还留着旧的连接信息，请到飞书云空间手动删除：" + old.URL, nil
	}
	return "", nil
}

// DispatchTask 向飞书「iBPC呆呆鸟群」发起新的开发任务话题；req.AttachDevProfile 为 true 时把个人开发机与 Git 信息加密打包送达呆呆鸟。
// 当 req.TaskID 为空或为 general 时，发起不关联特定开发项的通用协同话题（类似呆呆鸟）
func (s *WorkbenchService) DispatchTask(actor Actor, req model.DispatchTaskReq) (*model.Conversation, *model.Message, error) {
	if err := s.requireActor(actor); err != nil {
		return nil, nil, err
	}
	snap := s.cfg.Snapshot()

	// 旧接口兼容：task_id / task_ids（开发项 ID）转成开发清单条目
	legacy := make([]model.SourceItem, 0, len(req.TaskIDs)+1)
	for _, id := range append([]string{req.TaskID}, req.TaskIDs...) {
		if rid := model.DevRecordID(id); rid != "" {
			legacy = append(legacy, model.SourceItem{ListID: model.DevListID, RecordID: rid})
		}
	}
	// 清单条目（多选，兼容旧的单来源字段）
	srcItems, err := s.resolveSourceItems(append(append(legacy, model.SourceItem{ListID: req.SourceListID, RecordID: req.SourceRecordID}), req.SourceItems...))
	if err != nil {
		return nil, nil, err
	}
	if !sameListItems(0, srcItems) {
		return nil, nil, ErrCrossListItems
	}
	totalItems := len(srcItems)
	// 首个条目的展示信息（话题首帖、私密文档标题、模拟回复用）；不关联条目时为 nil
	var task *model.Task
	if totalItems > 0 {
		if req.AuthorizedTask != nil {
			task = req.AuthorizedTask
		} else {
			task = s.listItemBrief(srcItems[0])
		}
	}

	title := strings.TrimSpace(req.ConversationTitle)
	if title == "" && totalItems > 1 {
		title = MultiItemTitle(srcItems[0].Title, totalItems)
	}
	if title == "" && totalItems == 1 && srcItems[0].Title != "" {
		title = srcItems[0].Title
	}
	if title == "" {
		title = "通用协同会话"
	}
	titleRunes := []rune(title)
	if len(titleRunes) > 80 {
		title = string(titleRunes[:80])
	}

	// 严格按请求决定是否附带个人凭据私密文档（通用会话同样支持）；凭据未变化时复用同一份文档。
	// 创建失败则中止发起，不使用假链接兜底
	var secureDoc *feishu.SecureDocResult
	if req.AttachDevProfile {
		doc, err := s.ensureDevDoc(actor, task, &snap)
		if err != nil {
			if errors.Is(err, ErrDevProfileEmpty) {
				return nil, nil, err
			}
			return nil, nil, fmt.Errorf("创建凭据私密文档失败，已中止发起: %w", err)
		}
		secureDoc = doc
	}

	req.InitialPrompt = s.appendSkillLines(actor, req.InitialPrompt, req.SkillIDs)

	var rootMsgID, threadID string

	if !snap.Server.Mock && snap.Feishu.AppID != "" && snap.Feishu.GroupChatID != "" {
		rootMsgID, threadID, err = s.imService.DispatchTaskTopic(task, title, req.InitialPrompt, secureDoc, actor.displayName(), s.repoNames(actor, req.RepoIDs)...)
		if err != nil {
			return nil, nil, fmt.Errorf("向飞书群【%s】发起话题失败: %w", snap.Feishu.GroupName, err)
		}
	} else if snap.Server.Mock {
		rootMsgID = fmt.Sprintf("om_mock_%d", time.Now().UnixNano())
		threadID = fmt.Sprintf("omt_mock_%d", time.Now().UnixNano())
	} else {
		return nil, nil, fmt.Errorf("未配置飞书群聊或 AppID，无法发起真实话题")
	}

	now := time.Now()
	convID := fmt.Sprintf("conv_%s", rootMsgID)
	taskCode := ""
	if task != nil {
		taskCode = task.Code
	}

	// 发起人就是当前登录人（话题是以他本人的身份发出的）；之后的群话题同步也会以飞书里的真实发送人为准
	creatorID := actor.OpenID
	creatorName := actor.displayName()
	creatorAvatar := s.actorAvatar(actor)

	conv := &model.Conversation{
		ID: convID,
		// 新建时用户已在弹窗里选定条目或「不关联」
		BindingManual: true,
		TaskRowDirty:  hasDevItem(srcItems),
		Title:         title,
		SourceItems:   srcItems,
		RootMessageID: rootMsgID,
		ThreadID:      threadID,
		ChatID:        snap.Feishu.GroupChatID,
		CreatorID:     creatorID,
		CreatorName:   creatorName,
		CreatorAvatar: creatorAvatar,
		Status:        "active",
		MessageCount:  1,
		LastMessageAt: now,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	if secureDoc != nil {
		conv.DocToken = secureDoc.DocToken
		conv.DocURL = secureDoc.DocURL
	}

	conv.NormalizeSources()
	// AddConversation 落盘失败时会自行回滚内存插入
	if err := s.store.AddConversation(conv); err != nil {
		return nil, nil, fmt.Errorf("保存新会话失败: %w", err)
	}
	// 落盘本次关联条目的 JSON 证据快照（不在飞书群消息中出现）；线上模式只接受鉴权后快照，Mock 模式读取本地缓存
	var snapItems []model.SnapshotItem
	if len(srcItems) > 0 {
		if len(req.AuthorizedSnapshots) > 0 {
			snapItems = req.AuthorizedSnapshots
		} else if s.ViewerScopeMockMode() {
			snapItems = s.BuildLocalSnapshots(srcItems)
		}
		if len(snapItems) > 0 {
			first := snapItems[0]
			snapDoc := &model.ConversationSnapshot{
				ConversationID: conv.ID,
				CreatedAt:      now,
				CreatedBy:      creatorID,
				CreatedByName:  creatorName,
				ListID:         first.ListID,
				ListName:       first.ListName,
				AppToken:       first.AppToken,
				TableID:        first.TableID,
				Items:          snapItems,
			}
			if err := s.store.SaveConversationSnapshot(conv.ID, snapDoc); err != nil {
				log.Printf("⚠️ 保存发起会话快照失败 (会话 %s): %v", conv.ID, err)
			}
		}
	}

	if conv.TaskRowDirty {
		// 新会话关联了开发清单条目：立即在「开发任务」表建行（失败下次同步重试）
		s.syncTaskTable(conv.ID)
	}

	userContent := strings.TrimSpace(req.InitialPrompt)
	if userContent == "" {
		if len(snapItems) > 0 {
			userContent = buildNaturalFallbackPrompt(snapItems, "")
		} else if task == nil {
			userContent = fmt.Sprintf("请帮我一起看下「%s」。", title)
		} else {
			recID := strings.TrimSpace(task.BitableRecordID)
			if recID == "" {
				recID = strings.TrimSpace(task.ID)
			}
			if recID != "" {
				userContent = fmt.Sprintf("请帮我推进「%s」（条目 ID：%s）。", task.Title, recID)
			} else {
				userContent = fmt.Sprintf("请帮我推进「%s」。", task.Title)
			}
		}
	}
	if secureDoc != nil && strings.TrimSpace(secureDoc.DocToken) != "" {
		docID := strings.TrimSpace(secureDoc.DocToken)
		if !strings.Contains(userContent, docID) {
			if names := s.repoNames(actor, req.RepoIDs); len(names) > 0 {
				userContent += fmt.Sprintf("\n\n涉及仓库：%s，开发连接信息见文档：%s", strings.Join(names, "、"), docID)
			} else {
				userContent += fmt.Sprintf("\n\n开发连接信息见文档：%s", docID)
			}
		}
	}

	userMsg := &model.Message{
		ID:             fmt.Sprintf("msg_%d", now.UnixNano()),
		ConversationID: conv.ID,
		TaskCode:       taskCode,
		FeishuMsgID:    rootMsgID,
		SenderType:     "user",
		SenderName:     actor.displayName(),
		SenderAvatar:   s.actorAvatar(actor),
		MsgType:        "text",
		Content:        userContent,
		CreatedAt:      now,
	}
	if err := s.store.AddMessage(userMsg); err != nil {
		// 话题已在飞书发出，后续话题同步会重新拉取根消息。
		log.Printf("⚠️ 保存发起消息失败 (会话 %s): %v", conv.ID, err)
	}

	// 只有 mock/离线模式才用本地模拟器生成呆呆鸟回复（每条用户消息都回复）；真实模式等待飞书里的真实回复同步回来
	if isOffline(&snap) {
		dev := s.effectiveDevProfile(actor.OpenID)
		if botMsg := s.simulator.GenerateReply(task, conv, userContent, &dev); botMsg != nil {
			if err := s.store.AddMessage(botMsg); err != nil {
				log.Printf("⚠️ 保存模拟回复失败 (会话 %s): %v", conv.ID, err)
			}
		}
	}

	// 不再在发起会话时自动改状态：开发状态只由用户按多维表格真实选项显式修改，避免写入表中不存在的选项
	return conv, userMsg, nil
}

// repoNames 把页面选中的仓库 ID 换成显示名（只取本人画像里存在的；没选则返回 nil）
func (s *WorkbenchService) repoNames(actor Actor, ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	dev := s.effectiveDevProfile(actor.OpenID)
	var names []string
	for _, id := range ids {
		if r := dev.RepoByID(strings.TrimSpace(id)); r != nil {
			names = append(names, r.DisplayName())
		}
	}
	return names
}

// CreateConversation 为开发任务增加新的关联会话
func (s *WorkbenchService) CreateConversation(actor Actor, taskID, title, prompt string, attachDevProfile bool, repoIDs ...string) (*model.Conversation, error) {
	req := model.DispatchTaskReq{
		TaskID:            taskID,
		ConversationTitle: title,
		InitialPrompt:     prompt,
		AttachDevProfile:  attachDevProfile,
		RepoIDs:           repoIDs,
	}
	conv, _, err := s.DispatchTask(actor, req)
	return conv, err
}

// SyncGroupTopicsFromFeishu 从飞书群拉取话题帖子并与本地会话同步。
// 节流 + 单飞：同一时刻只跑一个，节流期内或已有同步在跑时直接返回上次结果。
func (s *WorkbenchService) SyncGroupTopicsFromFeishu() error {
	if s.fetchGroupTopics == nil && !s.cfg.Snapshot().Server.Mock {
		// 会话列表可直接返回缓存，等下次读取再尝试发现群话题。
		if !s.actorMu.TryLock() {
			return nil
		}
		defer s.actorMu.Unlock()
		s.activateLocked(model.SeedAdminOpenID)
	}
	s.topicMu.Lock()
	if s.topicRunning || (!s.topicDirty && !s.topicLastRun.IsZero() && time.Since(s.topicLastRun) < topicSyncInterval) {
		err := s.topicLastErr
		s.topicMu.Unlock()
		return err
	}
	s.topicRunning = true
	s.topicDirty = false
	s.topicMu.Unlock()

	err := s.syncGroupTopicsOnce()

	s.topicMu.Lock()
	s.topicRunning = false
	s.topicLastRun = time.Now()
	s.topicLastErr = err
	s.topicMu.Unlock()
	return err
}

func (s *WorkbenchService) syncGroupTopicsOnce() error {
	snap := s.cfg.Snapshot()
	fetch := s.fetchGroupTopics
	if s.projectID != "" && snap.Feishu.GroupChatID == "" {
		return nil
	}
	if fetch == nil {
		if snap.Server.Mock || s.imService == nil {
			return nil
		}
		fetch = s.imService.FetchGroupTopics
	}

	topics, err := fetch(snap.Feishu.GroupChatID)
	if err != nil {
		return err
	}

	now := time.Now()
	err = s.store.BatchConversations(func(b *storage.ConversationBatch) {
		for _, topic := range topics {
			if topic == nil || topic.MessageID == "" {
				continue
			}
			existing := b.FindByRootOrThread(topic.MessageID, topic.ThreadID)

			if existing != nil {
				before := existing.Clone()
				if topic.Title != "" {
					existing.Title = topic.Title
				}
				if topic.ThreadID != "" {
					existing.ThreadID = topic.ThreadID
				}
				if topic.SenderID != "" {
					existing.CreatorID = topic.SenderID
				}
				if topic.SenderName != "" && (topic.SenderName != "项目协作者" || existing.CreatorName == "") {
					existing.CreatorName = topic.SenderName
				}
				if topic.SenderAvatar != "" {
					existing.CreatorAvatar = topic.SenderAvatar
				}
				if topic.CreateTime.After(existing.LastMessageAt) {
					existing.LastMessageAt = topic.CreateTime
				}
				if !reflect.DeepEqual(existing, before) {
					existing.UpdatedAt = now
					b.MarkChanged()
				}
				continue
			}

			conv := &model.Conversation{
				ID:            fmt.Sprintf("conv_%s", topic.MessageID),
				Title:         topic.Title,
				RootMessageID: topic.MessageID,
				ThreadID:      topic.ThreadID,
				ChatID:        snap.Feishu.GroupChatID,
				CreatorID:     topic.SenderID,
				CreatorName:   topic.SenderName,
				CreatorAvatar: topic.SenderAvatar,
				Status:        "active",
				MessageCount:  1,
				LastMessageAt: topic.CreateTime,
				CreatedAt:     topic.CreateTime,
				UpdatedAt:     now,
			}
			b.Add(conv)
		}
	})
	return err
}

// GetAllConversations 获取所有会话列表
func (s *WorkbenchService) GetAllConversations() []*model.Conversation {
	if err := s.SyncGroupTopicsFromFeishu(); err != nil {
		log.Printf("⚠️ 同步飞书群话题失败: %v", err)
	}
	s.TriggerNewMessageCheck()
	convs := s.store.GetAllConversations()
	if convs == nil {
		return []*model.Conversation{}
	}
	return convs
}

// GetGeneralConversations 获取不关联开发项的通用会话列表
func (s *WorkbenchService) GetGeneralConversations() []*model.Conversation {
	if err := s.SyncGroupTopicsFromFeishu(); err != nil {
		log.Printf("⚠️ 同步飞书群话题失败: %v", err)
	}
	s.TriggerNewMessageCheck()
	convs := s.store.GetGeneralConversations()
	if convs == nil {
		return []*model.Conversation{}
	}
	return convs
}

// isRemoteRoot 根消息是否为真实飞书消息（非 mock/种子/测试）
func isRemoteRoot(rootID string) bool {
	return rootID != "" && strings.HasPrefix(rootID, "om_") &&
		!strings.HasPrefix(rootID, "om_mock_") &&
		!strings.HasPrefix(rootID, "om_seed_") &&
		!strings.HasPrefix(rootID, "om_test_")
}

// beginThreadFetch 会话级 5 秒节流 + 单飞；返回 true 表示本次需要真正拉取
func (s *WorkbenchService) beginThreadFetch(convID string) bool {
	s.threadMu.Lock()
	defer s.threadMu.Unlock()
	if s.threadRunning[convID] {
		return false
	}
	if last, ok := s.threadLastRun[convID]; ok && time.Since(last) < threadFetchInterval {
		return false
	}
	s.threadRunning[convID] = true
	return true
}

func (s *WorkbenchService) endThreadFetch(convID string) {
	s.threadMu.Lock()
	defer s.threadMu.Unlock()
	delete(s.threadRunning, convID)
	s.threadLastRun[convID] = time.Now()
}

// ConversationUnavailable caches a confirmed remote deletion for the reader who saw it.
func (s *WorkbenchService) ConversationUnavailable(convID, openID string) bool {
	s.threadMu.Lock()
	defer s.threadMu.Unlock()
	key := [2]string{convID, openID}
	if at, found := s.threadMissing[key]; found {
		if time.Since(at) < 15*time.Minute {
			return true
		}
		delete(s.threadMissing, key)
	}
	return false
}

// GetConversationMessages 获取会话历史消息（打开或刷新当前会话）。
// 立刻返回内存里的本地缓存，不等飞书，也不为清未读去重写整个数据文件。
// openID 是当前登录用户，后台同步用它切换个人令牌；读缓存本身不需要飞书令牌锁。
// 已有飞书游标时在后台只增量拉一页（最多 50 条）；还没有游标时在后台补一次全量。
// 第二个返回值表示这次是否已经在后台发起同步。mock 或非飞书话题不访问飞书。
func (s *WorkbenchService) GetConversationMessages(convID, openID string) ([]*model.Message, bool) {
	return s.conversationMessages(convID, openID, false)
}

// GetCachedConversationMessages 读取推送已入库的消息，避免每次推送再次请求飞书。
func (s *WorkbenchService) GetCachedConversationMessages(convID string) []*model.Message {
	messages, _ := s.conversationMessages(convID, "", true)
	return messages
}

func (s *WorkbenchService) conversationMessages(convID, openID string, cacheOnly bool) ([]*model.Message, bool) {
	conv := s.store.GetConversationByID(convID)
	if conv == nil {
		return nil, false
	}
	// 先拷出消息再清未读。清未读会把整个 workbench_store.json 落盘，不能挡在响应前面。
	local := s.store.GetMessagesByConversationID(convID)
	s.backfillConversationSenders(conv, openID, local, !cacheOnly)
	if conv.HasNew {
		id := conv.ID
		go func() {
			if err := s.store.ClearConversationNew(id); err != nil {
				log.Printf("⚠️ 清除会话新消息标记失败 (会话 %s): %v", id, err)
			}
		}()
	}

	snap := s.cfg.Snapshot()
	if cacheOnly || snap.Server.Mock || !isRemoteRoot(conv.RootMessageID) || s.fetchThreadMessages == nil {
		return s.withResourceURLs(conv.ID, local), false
	}
	if !s.beginThreadFetch(conv.ID) {
		return s.withResourceURLs(conv.ID, local), false
	}

	convCopy := *conv
	since, incremental := incrementalCursor(&convCopy, local)
	// 缺少有效 thread_id 时，先从根消息获取，再读取话题回复。
	if !strings.HasPrefix(convCopy.ThreadID, "omt_") {
		convCopy.ThreadID = ""
		incremental = false
	}
	includeRoot := incremental && convCopy.RootMessageID != "" && !hasFeishuMessageID(local, convCopy.RootMessageID)

	go s.runThreadSync(convCopy, openID, incremental, since, includeRoot)
	return s.withResourceURLs(conv.ID, local), true
}

// incrementalCursor 本地已经合并过飞书消息时，返回增量起点（最新一条带飞书 ID 的消息的创建时间）。
// 冷缓存返回 false，调用方补一次全量，避免只拿到最早的 50 条就把历史截断。
func incrementalCursor(conv *model.Conversation, msgs []*model.Message) (time.Time, bool) {
	if conv == nil || conv.HistoryPending || strings.TrimSpace(conv.RemoteLatestMsgID) == "" {
		return time.Time{}, false
	}
	if conv.HistoryCursorMS != 0 {
		return time.UnixMilli(conv.HistoryCursorMS).Add(-2 * time.Minute), true
	}
	var latest time.Time
	found := false
	for _, m := range msgs {
		if m == nil || m.FeishuMsgID == "" || m.CreatedAt.IsZero() {
			continue
		}
		if !found || m.CreatedAt.After(latest) {
			latest = m.CreatedAt
			found = true
		}
	}
	if found {
		latest = latest.Add(-2 * time.Minute)
	}
	return latest, found
}

func hasFeishuMessageID(msgs []*model.Message, id string) bool {
	if id == "" {
		return false
	}
	for _, m := range msgs {
		if m != nil && (m.FeishuMsgID == id || m.ID == id) {
			return true
		}
	}
	return false
}

// runThreadSync 在后台把飞书消息合并进本地库。调用方已经通过 beginThreadFetch 占住该会话。
// 默认拉取使用独立的个人令牌，共享客户端路径保留原有的锁和跳过逻辑。
func (s *WorkbenchService) runThreadSync(conv model.Conversation, openID string, incremental bool, since time.Time, includeRoot bool) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("⚠️ 同步话题消息异常 (会话 %s): %v", conv.ID, r)
		}
		s.endThreadFetch(conv.ID)
	}()

	var fetchCard func(string) (*model.Message, error)
	if s.imService != nil {
		fetchCard = s.imService.FetchMessageByIDAsBot
	}
	remote, err := func() ([]*model.Message, error) {
		if s.imService != nil && openID != "" && s.fetchThreadMessages != nil && s.fetchThreadIncremental != nil &&
			reflect.ValueOf(s.fetchThreadMessages).Pointer() == reflect.ValueOf(s.imService.FetchThreadMessages).Pointer() &&
			reflect.ValueOf(s.fetchThreadIncremental).Pointer() == reflect.ValueOf(s.imService.FetchThreadIncremental).Pointer() {
			im, err := s.actorIMFor(openID)
			if err != nil {
				return nil, err
			}
			if incremental {
				fetchCard = im.FetchMessageByID
				return im.FetchThreadIncremental(conv.ThreadID, conv.RootMessageID, since, includeRoot)
			}
			return im.FetchThreadMessages(conv.ThreadID, conv.RootMessageID)
		}
		if !s.actorMu.TryLock() {
			// 同一理由：消息同步是后台任务，锁被占用就跳过，下次轮询再拉，不排队。
			return nil, errActorLockBusy
		}
		defer s.actorMu.Unlock()
		s.activateLocked(openID)
		if incremental {
			if s.fetchThreadIncremental == nil {
				return nil, nil
			}
			return s.fetchThreadIncremental(conv.ThreadID, conv.RootMessageID, since, includeRoot)
		}
		return s.fetchThreadMessages(conv.ThreadID, conv.RootMessageID)
	}()
	if err != nil {
		if errors.Is(err, errActorLockBusy) {
			return
		}
		if errors.Is(err, feishu.ErrThreadDeleted) {
			s.threadMu.Lock()
			for key, at := range s.threadMissing {
				if time.Since(at) >= 15*time.Minute {
					delete(s.threadMissing, key)
				}
			}
			s.threadMissing[[2]string{conv.ID, openID}] = time.Now()
			s.threadMu.Unlock()
			return
		}
		if incremental {
			log.Printf("⚠️ 增量拉取飞书话题消息失败 (会话 %s)，保留本地消息: %v", conv.ID, err)
		} else {
			log.Printf("⚠️ 拉取飞书话题消息失败 (会话 %s)，保留本地消息: %v", conv.ID, err)
		}
		return
	}
	if incremental && fetchCard != nil {
		seen := make(map[string]bool, len(remote))
		for _, msg := range remote {
			if msg != nil {
				id := msg.FeishuMsgID
				if id == "" {
					id = msg.ID
				}
				seen[id] = true
			}
		}
		remote = append(remote, s.refreshActiveBotCards(conv.ID, seen, fetchCard)...)
	}
	if len(remote) > 0 {
		s.backfillConversationSenders(&conv, openID, remote, true)
		s.mergeRemoteMessages(&conv, remote, false)
	}
}

// TriggerNewMessageCheck 触发一次其他会话的「有无新消息」低频检查：30 秒节流 + 单飞，在后台 goroutine 执行，立即返回。
// 检查结果写回会话的 has_new，下一次拉会话列表时可见。mock 模式不检查。
func (s *WorkbenchService) TriggerNewMessageCheck() {
	snap := s.cfg.Snapshot()
	if snap.Server.Mock || s.fetchThreadLatest == nil {
		return
	}
	s.newCheckMu.Lock()
	if s.newCheckRunning || (!s.newCheckLastRun.IsZero() && time.Since(s.newCheckLastRun) < newCheckInterval) {
		s.newCheckMu.Unlock()
		return
	}
	s.newCheckRunning = true
	s.newCheckMu.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("⚠️ 新消息检查异常: %v", r)
			}
			s.newCheckMu.Lock()
			s.newCheckRunning = false
			s.newCheckLastRun = time.Now()
			s.newCheckMu.Unlock()
		}()
		if !s.actorMu.TryLock() {
			return // 后台任务不排队：锁忙就跳过本轮，30 秒后再试
		}
		defer s.actorMu.Unlock()
		s.activateLocked(model.SeedAdminOpenID)
		s.checkNewMessagesOnce()
	}()
}

// recentlyFetched 会话在 d 时间内同步过话题消息（当前打开的会话）
func (s *WorkbenchService) recentlyFetched(convID string, d time.Duration) bool {
	s.threadMu.Lock()
	defer s.threadMu.Unlock()
	if s.threadRunning[convID] {
		return true
	}
	last, ok := s.threadLastRun[convID]
	return ok && time.Since(last) < d
}

// checkNewMessagesOnce 对最近活跃的会话（最多 30 个）各取话题最新一条消息并与本地比较，有新消息则标记 has_new。
// 未授权/授权失效时静默结束；单个会话失败不影响其他会话，失败只汇总记一条日志。返回本轮新标记的会话数。
func (s *WorkbenchService) checkNewMessagesOnce() int {
	convs := s.store.GetAllConversations()
	sort.SliceStable(convs, func(i, j int) bool {
		return convs[i].LastMessageAt.After(convs[j].LastMessageAt)
	})

	var updates []storage.RemoteLatest
	failed := 0
	var firstErr error
	checked := 0
	for _, c := range convs {
		if checked >= newCheckMaxConvs {
			break
		}
		// 只检查真实飞书话题（thread_id 形如 omt_xxx；部分旧数据用根消息 ID 兜底，不能作为 thread 容器查询）
		if !isRemoteRoot(c.RootMessageID) || !strings.HasPrefix(c.ThreadID, "omt_") {
			continue
		}
		checked++
		if s.recentlyFetched(c.ID, newCheckSkipRecent) {
			continue // 当前打开的会话由消息接口的增量/全量同步负责
		}
		msgID, at, err := s.fetchThreadLatest(c.ThreadID)
		if err != nil {
			if errors.Is(err, feishu.ErrUserAuthRequired) || errors.Is(err, feishu.ErrUserAuthExpired) {
				return 0 // 未授权：静默跳过本轮
			}
			failed++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if msgID != "" {
			updates = append(updates, storage.RemoteLatest{ConvID: c.ID, MsgID: msgID, At: at})
		}
	}
	if failed > 0 {
		log.Printf("⚠️ 新消息检查：%d 个会话查询失败（首个错误: %v）", failed, firstErr)
	}
	if len(updates) == 0 {
		return 0
	}
	flagged, err := s.store.ApplyRemoteLatest(updates)
	if err != nil {
		log.Printf("⚠️ 新消息检查结果保存失败: %v", err)
		return 0
	}
	return len(flagged)
}

// SendMessage 在工作台对话框中发送消息（类似网页呆呆鸟），与飞书话题双向互通
func (s *WorkbenchService) SendMessage(actor Actor, convID string, req model.SendMessageReq) (*model.Message, *model.Message, error) {
	if err := s.requireActor(actor); err != nil {
		return nil, nil, err
	}
	conv := s.store.GetConversationByID(convID)
	if conv == nil {
		return nil, nil, fmt.Errorf("会话不存在: %s", convID)
	}
	snap := s.cfg.Snapshot()

	var task *model.Task
	if len(conv.SourceItems) > 0 {
		task = s.listItemBrief(conv.SourceItems[0])
	}

	now := time.Now()
	userMsg := &model.Message{
		ID:             fmt.Sprintf("msg_%d", now.UnixNano()),
		ConversationID: conv.ID,
		TaskCode:       convItemCode(conv),
		SenderType:     "user",
		SenderName:     actor.displayName(),
		SenderAvatar:   s.actorAvatar(actor),
		MsgType:        "text",
		Content:        req.Content,
		CreatedAt:      now,
	}

	isLocalOrMock := snap.Server.Mock ||
		strings.HasPrefix(conv.RootMessageID, "om_mock_") ||
		strings.HasPrefix(conv.RootMessageID, "om_seed_") ||
		strings.HasPrefix(conv.RootMessageID, "om_test_") ||
		strings.HasPrefix(conv.ID, "conv_test_") ||
		conv.RootMessageID == ""

	if !isLocalOrMock {
		replyMsgID, err := s.imService.SendThreadReply(conv.RootMessageID, req.Content)
		if err != nil {
			// 未授权/授权过期：原样包装返回，便于调用方 errors.Is 判断并提示去授权
			if errors.Is(err, feishu.ErrUserAuthRequired) || errors.Is(err, feishu.ErrUserAuthExpired) {
				return nil, nil, fmt.Errorf("发送消息到飞书群话题失败: %w", err)
			}
			// 飞书报 99992354（message_id not exist）：话题根消息已被删除或失效。不能假装发送成功——
			// 否则用户以为发出去了，群里其实没有。明确报错，让用户新建会话。
			if strings.Contains(err.Error(), "99992354") {
				log.Printf("[SendMessage] 话题根消息 %s 在飞书群中不存在(已删除或已失效): %v", conv.RootMessageID, err)
				return nil, nil, fmt.Errorf("%w（根消息 %s）", ErrRemoteMessageNotFound, conv.RootMessageID)
			}
			return nil, nil, fmt.Errorf("发送消息到飞书群话题失败: %w", err)
		} else {
			userMsg.FeishuMsgID = replyMsgID
		}
	}

	if err := s.store.AddMessage(userMsg); err != nil {
		if userMsg.FeishuMsgID == "" {
			return nil, nil, err
		}
		log.Printf("飞书消息 %s 已发送，本地缓存保存失败: %v", userMsg.FeishuMsgID, err)
	}

	// 通用会话（task == nil）同样需要回复；但只有 mock/离线模式才用本地模拟器生成（每条用户消息都回复），
	// 真实模式不插入模拟回复，等待飞书话题里呆呆鸟的真实回复同步回来
	var botMsg *model.Message
	if isOffline(&snap) {
		dev := s.effectiveDevProfile(actor.OpenID)
		botMsg = s.simulator.GenerateReply(task, conv, req.Content, &dev)
		if botMsg != nil {
			if err := s.store.AddMessage(botMsg); err != nil {
				log.Printf("⚠️ 保存模拟回复失败 (会话 %s): %v", conv.ID, err)
			}
		}
	}

	return userMsg, botMsg, nil
}

// UploadFile 待发送的附件
type UploadFile struct {
	Name string
	Data []byte
}

// SendMixed 文字 + 附件合并成一条飞书 post 消息发到会话话题：
// 图片传 IM 图片接口内嵌在消息里；其它文件上传到发送人自己云盘的「呆呆鸟附件缓存」文件夹，把链接放进消息。
// 没有文字就不带文字（不替用户补任何话）。无附件时等同普通文字消息。
// RefLink 随消息发出的链接引用（从工作区拖进输入框的文件）
type RefLink struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func (s *WorkbenchService) SendMixed(actor Actor, convID, text string, files []UploadFile, refs []RefLink) (*model.Message, *model.Message, error) {
	text = strings.TrimSpace(text)
	var okRefs []RefLink
	for _, r := range refs {
		if strings.HasPrefix(r.URL, "https://") && strings.TrimSpace(r.Name) != "" {
			okRefs = append(okRefs, RefLink{Name: strings.TrimSpace(r.Name), URL: r.URL})
		}
	}
	refs = okRefs
	if len(files) == 0 && len(refs) == 0 {
		if text == "" {
			return nil, nil, fmt.Errorf("发送内容不能为空")
		}
		return s.SendMessage(actor, convID, model.SendMessageReq{Content: text})
	}
	if err := s.requireActor(actor); err != nil {
		return nil, nil, err
	}
	conv := s.store.GetConversationByID(convID)
	if conv == nil {
		return nil, nil, fmt.Errorf("会话不存在: %s", convID)
	}
	// 先整体校验大小，避免传到一半才失败
	for i := range files {
		files[i].Name = filepath.Base(files[i].Name)
		f := files[i]
		if len(f.Data) == 0 {
			return nil, nil, fmt.Errorf("「%s」是空文件", f.Name)
		}
		if feishu.IsImageUpload(f.Name) {
			if len(f.Data) > feishu.MaxUploadImageBytes {
				return nil, nil, fmt.Errorf("%w：图片「%s」不能超过 10MB", feishu.ErrUploadTooLarge, f.Name)
			}
		} else if len(f.Data) > feishu.MaxUploadFileBytes {
			return nil, nil, fmt.Errorf("%w：文件「%s」不能超过 20MB", feishu.ErrUploadTooLarge, f.Name)
		}
	}
	snap := s.cfg.Snapshot()
	isLocalOrMock := snap.Server.Mock ||
		strings.HasPrefix(conv.RootMessageID, "om_mock_") ||
		strings.HasPrefix(conv.RootMessageID, "om_seed_") ||
		strings.HasPrefix(conv.RootMessageID, "om_test_") ||
		strings.HasPrefix(conv.ID, "conv_test_") ||
		conv.RootMessageID == ""
	if isLocalOrMock {
		var sb strings.Builder
		sb.WriteString(text)
		for _, r := range refs {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString("🔗 [" + r.Name + "](" + r.URL + ")")
		}
		for _, f := range files {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString("📎 " + f.Name + "（离线模式：未发送到飞书）")
		}
		return s.SendMessage(actor, convID, model.SendMessageReq{Content: sb.String()})
	}

	var items []feishu.PostItem
	if text != "" {
		items = append(items, feishu.PostItem{Text: text})
	}
	var imgKeys []string
	type link struct{ name, url string }
	var links []link
	for _, f := range files {
		if feishu.IsImageUpload(f.Name) {
			key, err := s.imService.UploadIMImage(f.Name, f.Data)
			if err != nil {
				return nil, nil, err
			}
			imgKeys = append(imgKeys, key)
			items = append(items, feishu.PostItem{ImageKey: key})
			continue
		}
		u, err := s.UploadToProjectDriveCache(actor.OpenID, f)
		if err != nil && (errors.Is(err, feishu.ErrDrivePermission) || feishu.IsMissingScopeError(err)) {
			log.Printf("⚠️ 应用云盘缓存目录缺少权限，回退到发送人个人云盘上传: %v", err)
			u, err = s.uploadToDriveCache(actor.OpenID, f)
		}
		if err != nil {
			return nil, nil, err
		}
		links = append(links, link{f.Name, u})
		items = append(items, feishu.PostItem{LinkText: f.Name, LinkURL: u})
	}
	for _, r := range refs {
		items = append(items, feishu.PostItem{LinkText: r.Name, LinkURL: r.URL})
	}
	msgID, err := s.imService.SendThreadPost(conv.RootMessageID, items)
	if err != nil {
		if errors.Is(err, feishu.ErrUserAuthRequired) || errors.Is(err, feishu.ErrUserAuthExpired) {
			return nil, nil, fmt.Errorf("发送消息到飞书群话题失败: %w", err)
		}
		if strings.Contains(err.Error(), "99992354") {
			return nil, nil, fmt.Errorf("%w（根消息 %s）", ErrRemoteMessageNotFound, conv.RootMessageID)
		}
		return nil, nil, fmt.Errorf("发送消息到飞书群话题失败: %w", err)
	}
	var parts []string
	if text != "" {
		parts = append(parts, text)
	}
	for _, k := range imgKeys {
		parts = append(parts, feishu.ImageEchoMarkdown(msgID, k))
	}
	for _, l := range links {
		parts = append(parts, "📎 ["+l.name+"]("+l.url+")")
	}
	for _, r := range refs {
		parts = append(parts, "🔗 ["+r.Name+"]("+r.URL+")")
	}
	now := time.Now()
	userMsg := &model.Message{
		ID:             fmt.Sprintf("msg_%d", now.UnixNano()),
		ConversationID: conv.ID,
		TaskCode:       convItemCode(conv),
		SenderType:     "user",
		SenderName:     actor.displayName(),
		SenderAvatar:   s.actorAvatar(actor),
		MsgType:        "text",
		Content:        strings.Join(parts, "\n\n"),
		FeishuMsgID:    msgID,
		CreatedAt:      now,
	}
	if err := s.store.AddMessage(userMsg); err != nil {
		log.Printf("飞书消息 %s 已发送，本地缓存保存失败: %v", msgID, err)
	}
	return userMsg, nil, nil
}

// uploadToDriveCache 把文件传到发送人云盘的缓存文件夹（不存在则创建；文件夹被删则重建一次）并返回链接
func (s *WorkbenchService) uploadToDriveCache(openID string, f UploadFile) (string, error) {
	folder := s.store.GetDriveCacheFolder(openID)
	create := func() (string, error) {
		tok, err := s.imService.CreateDriveFolder(feishu.DriveCacheFolderName)
		if err != nil {
			return "", err
		}
		if err := s.store.SetDriveCacheFolder(openID, tok); err != nil {
			log.Printf("⚠️ 保存云盘缓存文件夹失败: %v", err)
		}
		return tok, nil
	}
	var err error
	if folder == "" {
		if folder, err = create(); err != nil {
			return "", err
		}
	}
	tok, err := s.imService.UploadDriveFile(folder, f.Name, f.Data)
	if err != nil && !errors.Is(err, feishu.ErrDrivePermission) && !errors.Is(err, feishu.ErrUploadTooLarge) &&
		!errors.Is(err, feishu.ErrUserAuthRequired) && !errors.Is(err, feishu.ErrUserAuthExpired) {
		// 多半是文件夹被用户删了：重建后再试一次
		if folder, err = create(); err != nil {
			return "", err
		}
		tok, err = s.imService.UploadDriveFile(folder, f.Name, f.Data)
	}
	if err != nil {
		return "", err
	}
	return s.imService.DriveFileURL(tok)
}

// ResolveLinkTitles 批量取飞书链接的文档名（用发起人的身份查，每人独立缓存；最多 50 个）
func (s *WorkbenchService) ResolveLinkTitles(actor Actor, urls []string) map[string]string {
	if actor.OpenID == "" || len(urls) == 0 || s.imService == nil {
		return map[string]string{}
	}
	if len(urls) > 50 {
		urls = urls[:50]
	}
	if s.accountStore != nil {
		im, err := s.actorIMFor(actor.OpenID)
		if err == nil {
			return im.ResolveLinkTitles(actor.OpenID, urls)
		}
		if s.cfg == nil || !s.ViewerScopeMockMode() {
			return map[string]string{}
		}
	}
	return s.imService.ResolveLinkTitles(actor.OpenID, urls)
}

// ---- 工作区（每人独立关联飞书文件夹/文件/知识库节点）----

func (s *WorkbenchService) validWorkspaceScope(scope string) error {
	switch {
	case scope == "project":
		return nil
	case strings.HasPrefix(scope, "conv:"):
		if s.store.GetConversationByID(strings.TrimPrefix(scope, "conv:")) != nil {
			return nil
		}
	case strings.HasPrefix(scope, "item:"):
		// item:<清单ID>:<record_id>
		if listID, rid, ok := strings.Cut(strings.TrimPrefix(scope, "item:"), ":"); ok && rid != "" && s.store.GetListDef(listID) != nil {
			for _, r := range s.store.GetListCache(listID).Records {
				if r.RecordID == rid {
					return nil
				}
			}
		}
	}
	return fmt.Errorf("关联范围无效: %s", scope)
}

// GetWorkspaceLinks 我在本项目、会话或清单条目下关联的内容
func (s *WorkbenchService) GetWorkspaceLinks(actor Actor, scope string) ([]model.WorkspaceLink, error) {
	if actor.OpenID == "" {
		return nil, ErrNoActor
	}
	if err := s.validWorkspaceScope(scope); err != nil {
		return nil, err
	}
	links := s.store.GetWorkspaceLinks(actor.OpenID, scope)
	for i := range links {
		links[i].IsGlobal = false
	}
	return links, nil
}

// AddWorkspaceLink 关联一个飞书对象（名称与类型以前端选择时看到的为准，只做格式校验）
func (s *WorkbenchService) AddWorkspaceLink(actor Actor, scope string, l model.WorkspaceLink) (model.WorkspaceLink, error) {
	if actor.OpenID == "" {
		return l, ErrNoActor
	}
	if err := s.validWorkspaceScope(scope); err != nil {
		return l, err
	}
	l.Name = strings.TrimSpace(l.Name)
	if l.Source != "drive" && l.Source != "wiki" {
		return l, fmt.Errorf("来源无效")
	}
	switch l.Kind {
	case "folder", "file":
		if l.Source != "drive" || !feishu.ValidLinkToken(l.Token) {
			return l, fmt.Errorf("云盘对象标识无效")
		}
	case "space":
		if l.Source != "wiki" || l.SpaceID == "" {
			return l, fmt.Errorf("知识库空间标识无效")
		}
	case "node":
		if l.Source != "wiki" || l.SpaceID == "" || !feishu.ValidLinkToken(l.Token) {
			return l, fmt.Errorf("知识库节点标识无效")
		}
	default:
		return l, fmt.Errorf("类型无效")
	}
	if l.Name == "" {
		return l, fmt.Errorf("名称不能为空")
	}
	if !strings.HasPrefix(l.URL, "https://") {
		l.URL = ""
	}
	l.IsGlobal = false
	return s.store.AddWorkspaceLink(actor.OpenID, scope, l)
}

// RemoveWorkspaceLink 取消关联
func (s *WorkbenchService) RemoveWorkspaceLink(actor Actor, scope, id string) error {
	if actor.OpenID == "" {
		return ErrNoActor
	}
	if err := s.validWorkspaceScope(scope); err != nil {
		return err
	}
	return s.store.RemoveWorkspaceLink(actor.OpenID, scope, id)
}

// BrowseWorkspace 列一层目录。source=drive：parent 为文件夹 token（空=根）；
// source=wiki：space 为空=列空间，space 非空=列该空间下 parent 的子节点。
func (s *WorkbenchService) BrowseWorkspace(actor Actor, source, space, parent, page string) ([]feishu.WSNode, string, error) {
	if err := s.requireActor(actor); err != nil {
		return nil, "", err
	}
	snap := s.cfg.Snapshot()
	if snap.Server.Mock || s.imService == nil {
		return mockBrowse(source, space, parent), "", nil
	}
	switch source {
	case "drive":
		return s.imService.BrowseDrive(parent, page)
	case "wiki":
		if space == "" {
			return s.imService.BrowseWikiSpaces(page)
		}
		return s.imService.BrowseWikiNodes(space, parent, page)
	}
	return nil, "", fmt.Errorf("来源无效")
}

// mockBrowse 离线/演示模式下的假目录（只用于界面自测，不连飞书）
func mockBrowse(source, space, parent string) []feishu.WSNode {
	switch {
	case source == "drive" && parent == "":
		return []feishu.WSNode{
			{Name: "网页呆呆鸟", Source: "drive", Kind: "folder", Token: "mockfolder0001", Expandable: true, URL: "https://example.feishu.cn/drive/folder/mockfolder0001"},
			{Name: "需求说明.docx", Source: "drive", Kind: "file", Token: "mockfile00001", ObjType: "docx", URL: "https://example.feishu.cn/docx/mockfile00001"},
		}
	case source == "drive" && parent == "mockfolder0001":
		return []feishu.WSNode{
			{Name: "子文件夹", Source: "drive", Kind: "folder", Token: "mockfolder0002", Expandable: true, URL: "https://example.feishu.cn/drive/folder/mockfolder0002"},
			{Name: "会议纪要.docx", Source: "drive", Kind: "file", Token: "mockfile00002", ObjType: "docx", URL: "https://example.feishu.cn/docx/mockfile00002"},
		}
	case source == "drive" && parent == "mockfolder0002":
		return []feishu.WSNode{{Name: "截图.png", Source: "drive", Kind: "file", Token: "mockfile00003", ObjType: "file", URL: "https://example.feishu.cn/file/mockfile00003"}}
	case source == "wiki" && space == "":
		return []feishu.WSNode{{Name: "百胜 iBPC 项目", Source: "wiki", Kind: "space", SpaceID: "mockspace01", Expandable: true}}
	case source == "wiki" && parent == "":
		return []feishu.WSNode{{Name: "01 项目管理", Source: "wiki", Kind: "node", Token: "mocknode00001", SpaceID: space, ObjType: "docx", Expandable: true, URL: "https://example.feishu.cn/wiki/mocknode00001"}}
	case source == "wiki":
		return []feishu.WSNode{{Name: "项目计划", Source: "wiki", Kind: "node", Token: "mocknode00002", SpaceID: space, ObjType: "docx", URL: "https://example.feishu.cn/wiki/mocknode00002"}}
	}
	return nil
}

// CopyToWorkspaceReq 把会话里的文件复制一份到云盘文件夹
type CopyToWorkspaceReq struct {
	Kind            string `json:"kind"`     // link：飞书链接；im：消息里的图片/文件
	URL             string `json:"url"`      // kind=link
	Name            string `json:"name"`     // 新文件名（可空，link 时回退为文档标题）
	ConvID          string `json:"conv_id"`  // kind=im
	MsgID           string `json:"msg_id"`   // kind=im
	Key             string `json:"key"`      // kind=im
	ResType         string `json:"res_type"` // kind=im：image | file
	FolderID        string `json:"folder_token"`
	DestSource      string `json:"dest_source,omitempty"` // drive | wiki
	DestSpaceID     string `json:"dest_space_id,omitempty"`
	DestParentToken string `json:"dest_parent_token,omitempty"`
	SourceWikiNode  string `json:"source_wiki_node,omitempty"`
}

// CopyToWorkspace 返回新文件名与链接。云文档/云盘文件走飞书复制接口；消息里的图片/文件先下载再上传。
func (s *WorkbenchService) CopyToWorkspace(actor Actor, req CopyToWorkspaceReq) (string, string, error) {
	if actor.OpenID == "" {
		return "", "", ErrNoActor
	}
	if req.Kind != "link" {
		if err := s.requireActor(actor); err != nil {
			return "", "", err
		}
	}
	if s.cfg.Snapshot().Server.Mock || s.imService == nil {
		return "", "", fmt.Errorf("离线模式不能复制到飞书")
	}
	im := s.imService
	if req.Kind == "link" {
		var err error
		im, err = s.actorIMFor(actor.OpenID)
		if err != nil {
			return "", "", feishu.ErrUserAuthRequired
		}
	}
	name := strings.TrimSpace(req.Name)
	// Wiki sources use Wiki node tokens (not the underlying document tokens).
	// User-token permission checks on source and destination are performed by Feishu.
	wikiNode := strings.TrimSpace(req.SourceWikiNode)
	if req.Kind == "link" {
		if link, ok := feishu.ParseFeishuLink(req.URL); ok && link.Kind == "wiki" {
			wikiNode = link.Token
		}
	}
	if req.DestSource == "wiki" {
		if req.DestSpaceID == "" || (req.DestParentToken != "" && !feishu.ValidLinkToken(req.DestParentToken)) {
			return "", "", fmt.Errorf("目标知识库目录无效")
		}
		if wikiNode != "" {
			return im.CopyWikiNode(wikiNode, req.DestSpaceID, req.DestParentToken, name)
		}
		switch req.Kind {
		case "im":
			res, fileName, err := s.fetchChatResourceForWorkspace(actor, req)
			if err != nil {
				return "", "", err
			}
			stageFolder, err := im.EnsureWorkspaceStageFolder()
			if err != nil {
				return "", "", err
			}
			stagedToken, err := im.UploadDriveFile(stageFolder, fileName, res.Data)
			if err != nil {
				return "", "", err
			}
			_, movedTitle, wikiURL, err := im.MoveDocToWiki(req.DestSpaceID, req.DestParentToken, "file", stagedToken)
			if err != nil {
				_ = im.DeleteDriveFile(stagedToken, "file")
				return "", "", err
			}
			if movedTitle == "" {
				movedTitle = fileName
			}
			return movedTitle, wikiURL, nil
		case "link":
			l, ok := feishu.ParseFeishuLink(req.URL)
			if !ok {
				return "", "", fmt.Errorf("不是飞书文档链接")
			}
			if l.Kind == "folder" || l.Kind == "doc" {
				return "", "", fmt.Errorf("暂不支持直接把「%s」类型移入知识库", l.Kind)
			}
			if name == "" {
				name = im.ResolveLinkTitles(actor.OpenID, []string{req.URL})[req.URL]
			}
			if name == "" {
				return "", "", fmt.Errorf("取不到文档名称，请重试")
			}
			stageFolder, err := im.EnsureWorkspaceStageFolder()
			if err != nil {
				return "", "", err
			}
			stagedToken, _, err := im.CopyDriveFile(l.Token, l.Kind, stageFolder, name)
			if err != nil {
				return "", "", err
			}
			_, movedTitle, wikiURL, err := im.MoveDocToWiki(req.DestSpaceID, req.DestParentToken, l.Kind, stagedToken)
			if err != nil {
				_ = im.DeleteDriveFile(stagedToken, l.Kind)
				return "", "", err
			}
			if movedTitle == "" {
				movedTitle = name
			}
			return movedTitle, wikiURL, nil
		default:
			return "", "", fmt.Errorf("类型无效")
		}
	}
	if req.DestSource != "" && req.DestSource != "drive" {
		return "", "", fmt.Errorf("目标来源无效")
	}
	if !feishu.ValidLinkToken(req.FolderID) {
		return "", "", fmt.Errorf("目标云盘文件夹无效")
	}
	if wikiNode != "" {
		origin, err := im.GetWikiNode(wikiNode)
		if err != nil {
			return "", "", err
		}
		if origin.ObjToken == "" || origin.ObjType == "" {
			return "", "", fmt.Errorf("知识库页面缺少可复制的真实文档标识")
		}
		if name == "" {
			name = origin.Title
		}
		_, url, err := im.CopyDriveFile(origin.ObjToken, origin.ObjType, req.FolderID, name)
		return name, url, err
	}
	switch req.Kind {
	case "link":
		l, ok := feishu.ParseFeishuLink(req.URL)
		if !ok {
			return "", "", fmt.Errorf("不是飞书文档链接")
		}
		switch l.Kind {
		case "wiki":
			return "", "", fmt.Errorf("知识库文档暂不支持复制，请先把它的原文档链接拖过来")
		case "folder":
			return "", "", fmt.Errorf("文件夹不支持复制")
		}
		if name == "" {
			name = im.ResolveLinkTitles(actor.OpenID, []string{req.URL})[req.URL]
		}
		if name == "" {
			return "", "", fmt.Errorf("取不到文档名称，请重试")
		}
		_, u, err := im.CopyDriveFile(l.Token, l.Kind, req.FolderID, name)
		return name, u, err
	case "im":
		res, fileName, err := s.fetchChatResourceForWorkspace(actor, req)
		if err != nil {
			return "", "", err
		}
		tok, err := im.UploadDriveFile(req.FolderID, fileName, res.Data)
		if err != nil {
			return "", "", err
		}
		u, _ := im.DriveFileURL(tok)
		return fileName, u, nil
	}
	return "", "", fmt.Errorf("类型无效")
}

func (s *WorkbenchService) fetchChatResourceForWorkspace(actor Actor, req CopyToWorkspaceReq) (*MessageResource, string, error) {
	conv := s.GetConversation(req.ConvID)
	if conv == nil {
		return nil, "", fmt.Errorf("会话不存在")
	}
	if !s.cfg.Snapshot().Server.Mock {
		// CopyToWorkspace is called under the Feishu actor lock; do not
		// invoke RequireChatMember (which would attempt to take it again).
		current := s.client.GetUserAuth()
		if current == nil || current.OpenID != actor.OpenID {
			return nil, "", ErrChatMembershipUnverified
		}
		member, checkErr := s.imService.IsInChat(conv.ChatID)
		if checkErr != nil {
			return nil, "", ErrChatMembershipUnverified
		}
		if !member {
			return nil, "", ErrNotChatMember
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = req.Key
	}
	res, err := s.getMessageResourceLocked(actor.OpenID, req.ConvID, req.MsgID, req.Key, req.ResType)
	if err != nil {
		return nil, "", fmt.Errorf("读取会话里的文件失败: %w", err)
	}
	if req.ResType == feishu.ResTypeImage && filepath.Ext(name) == "" {
		name += ".png"
	}
	return res, name, nil
}

// SetConversationTitle 设置会话自定义标题（≤20 字；空=恢复默认）
func (s *WorkbenchService) SetConversationTitle(convID, title string) (string, error) {
	title = strings.TrimSpace(title)
	if len([]rune(title)) > 80 {
		return "", fmt.Errorf("标题不能超过 80 个字")
	}
	if err := s.store.SetConvTitle(convID, title); err != nil {
		return "", err
	}
	return title, nil
}

// SetConversationPin 置顶 / 取消置顶（每人独立）
func (s *WorkbenchService) SetConversationPin(actor Actor, convID string, pinned bool) error {
	if actor.OpenID == "" {
		return ErrNoActor
	}
	return s.store.SetConvPin(actor.OpenID, convID, pinned)
}

// GetConversationPins 某人的置顶表：conversation_id → 置顶时间(毫秒)
func (s *WorkbenchService) GetConversationPins(actor Actor) map[string]int64 {
	return s.store.GetConvPins(actor.OpenID)
}

// SetConversationArchive 归档 / 取消归档（每人独立；归档时同步取消置顶）
func (s *WorkbenchService) SetConversationArchive(actor Actor, convID string, archived bool) error {
	if actor.OpenID == "" {
		return ErrNoActor
	}
	return s.store.SetConvArchive(actor.OpenID, convID, archived)
}

// GetConversationArchives 某人的归档表：conversation_id → 归档时间(毫秒)
func (s *WorkbenchService) GetConversationArchives(actor Actor) map[string]int64 {
	return s.store.GetConvArchives(actor.OpenID)
}

// ApplyConversationArchives 按当前登录人为会话列表填充 Archived / ArchivedAt 视图字段。
func (s *WorkbenchService) ApplyConversationArchives(actor Actor, convs []*model.Conversation) {
	if actor.OpenID == "" || len(convs) == 0 {
		return
	}
	archives := s.store.GetConvArchives(actor.OpenID)
	for _, c := range convs {
		if c == nil {
			continue
		}
		if t, ok := archives[c.ID]; ok {
			c.Archived = true
			c.ArchivedAt = t
		} else {
			c.Archived = false
			c.ArchivedAt = 0
		}
	}
}

// GetUserAuth 获取当前用户的飞书个人身份授权状态
func (s *WorkbenchService) GetUserAuth() *model.FeishuUserAuth {
	return s.client.GetUserAuth()
}

// HasPersonalAuthorization reports whether the given member has saved credentials.
func (s *WorkbenchService) HasPersonalAuthorization(openID string) bool {
	auth := s.personalAuth(openID)
	return auth != nil && (auth.AccessToken != "" || auth.RefreshToken != "")
}

// GenerateOAuthURL 生成引导用户在飞书网页端授权的 URL
func (s *WorkbenchService) GenerateDevDocOAuthURL(redirectURI, state string) string {
	return s.client.GenerateDevDocOAuthURL(redirectURI, state)
}

func (s *WorkbenchService) GenerateWorkspaceOAuthURL(redirectURI, state string, includeDevDoc bool) string {
	return s.client.GenerateWorkspaceOAuthURL(redirectURI, state, includeDevDoc)
}

func (s *WorkbenchService) GenerateOAuthURL(redirectURI, state string) string {
	return s.client.GenerateOAuthURL(redirectURI, state)
}

// GetBitableTables 获取当前凭证可见的所有多维表格工作表
func (s *WorkbenchService) GetBitableTables() ([]model.BitableTableInfo, error) {
	snap := s.cfg.Snapshot()
	return s.bitableService.GetTables(snap.Bitable.AppToken)
}

// TestBitableAccess 测试当前凭证对指定多维表格的读取权限
func (s *WorkbenchService) TestBitableAccess() (map[string]interface{}, error) {
	snap := s.cfg.Snapshot()
	appToken := snap.Bitable.AppToken
	if appToken == "" {
		return nil, fmt.Errorf("多维表格 app_token 未配置")
	}

	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables?page_size=100", appToken)
	respBytes, err := s.client.DoRequest("GET", path, nil)
	if err != nil {
		return nil, err
	}

	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []struct {
				TableID string `json:"table_id"`
				Name    string `json:"name"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return nil, fmt.Errorf("解析飞书多维表格响应失败: %w", err)
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("飞书接口返回错误 [code=%d]: %s", resp.Code, resp.Msg)
	}

	auth := s.client.GetUserAuth()
	operator := "企业自建应用 (WorkBuddy)"
	if auth != nil && auth.AccessToken != "" {
		name := auth.Name
		if name == "" {
			name = snap.Bitable.CurrentUser
		}
		if auth.OpenID != "" {
			operator = fmt.Sprintf("个人身份 (%s / %s)", name, auth.OpenID)
		} else {
			operator = fmt.Sprintf("个人身份 (%s)", name)
		}
	}

	return map[string]interface{}{
		"success":     true,
		"operator":    operator,
		"table_count": len(resp.Data.Items),
		"tables":      resp.Data.Items,
	}, nil
}

func (s *WorkbenchService) getUserAvatarByName(name string) string {
	return s.store.GetUserAvatar(name)
}

// GetUserAvatars 获取通讯录人员姓名与飞书头像映射字典
func (s *WorkbenchService) GetUserAvatars() map[string]string {
	avatars := make(map[string]string)
	add := func(name, openID, avatar string) {
		if avatar == "" {
			return
		}
		if name != "" {
			avatars[name] = avatar
		}
		if openID != "" {
			avatars[openID] = avatar
		}
	}
	for id, profile := range s.commChatRoot().store.SenderProfiles() {
		add(profile.Name, id, profile.Avatar)
	}
	if root := s.commChatRoot(); root != s {
		for _, m := range root.store.GetProjectMembers() {
			add(m.Name, m.OpenID, m.AvatarURL)
		}
	}
	for _, m := range s.store.GetProjectMembers() {
		add(m.Name, m.OpenID, m.AvatarURL)
	}
	if s.accountStore != nil {
		for _, u := range s.accountStore.ListWorkbenchUsers() {
			add(u.Name, u.OpenID, u.AvatarURL)
		}
	}
	avatars["呆呆鸟"] = s.store.GetUserAvatar("呆呆鸟")
	return avatars
}

// GetProjectMembers 获取所有缓存的项目成员
func (s *WorkbenchService) GetProjectMembers() map[string]model.UserProfileInfo {
	return s.store.GetProjectMembers()
}

// sameListItems 新建会话关联的条目须来自同一个清单（devCount 为旧参数，恒为 0）
func sameListItems(devCount int, src []model.SourceItem) bool {
	if devCount > 0 && len(src) > 0 {
		return false
	}
	for _, it := range src {
		if it.ListID != src[0].ListID {
			return false
		}
	}
	return true
}

// hasDevItem 是否含开发清单条目（需要同步「开发任务」表）
func hasDevItem(items []model.SourceItem) bool {
	for _, it := range items {
		if it.ListID == model.DevListID {
			return true
		}
	}
	return false
}

// listItemBrief 清单条目的展示摘要（话题首帖、私密文档、模拟回复用）：编号=「清单名 #位置」，标题=条目标题，
// 负责人=清单负责人字段的值。条目已不在缓存里时只带快照标题。
func (s *WorkbenchService) listItemBrief(it model.SourceItem) *model.Task {
	def := s.store.GetListDef(it.ListID)
	name := it.ListID
	if def != nil {
		name = def.Name
	}
	brief := &model.Task{ID: it.RecordID, Code: name, Title: it.Title, BitableRecordID: it.RecordID}
	if def == nil {
		return brief
	}
	cache := s.store.GetListCache(def.ID)
	for i, r := range cache.Records {
		if r.RecordID != it.RecordID {
			continue
		}
		brief.Code = fmt.Sprintf("%s #%d", name, i+1)
		if brief.Title == "" {
			brief.Title = strings.TrimSpace(r.Fields[listTitleField(def, cache.Fields)])
		}
		if def.AssigneeField != "" {
			brief.Assignee = strings.TrimSpace(r.Fields[def.AssigneeField])
		}
		brief.Fields = make(map[string]interface{}, len(r.Fields))
		for k, v := range r.Fields {
			brief.Fields[k] = v
		}
		break
	}
	return brief
}

// GetSourceConversations 关联了某个清单条目的会话
func (s *WorkbenchService) GetSourceConversations(listID, recordID string) []*model.Conversation {
	if err := s.SyncGroupTopicsFromFeishu(); err != nil {
		log.Printf("⚠️ 同步飞书群话题失败: %v", err)
	}
	s.TriggerNewMessageCheck()
	return s.store.GetConversationsBySource(listID, recordID)
}

// convItemCode 消息冗余的「编号」：会话首个关联条目的标题快照（无关联为空）
func convItemCode(conv *model.Conversation) string {
	if conv == nil || len(conv.SourceItems) == 0 {
		return ""
	}
	return conv.SourceItems[0].Title
}
