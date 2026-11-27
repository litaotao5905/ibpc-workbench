package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/model"
)

// ErrConversationNotFound 会话不存在
var ErrConversationNotFound = errors.New("会话不存在")

// defaultStatusField 未配置状态列名时本地 Fields 使用的列名
const defaultStatusField = "状态"

type StoreData struct {
	LocalBridgeDevices map[string][]model.LocalBridgeDevice `json:"local_bridge_devices,omitempty"`

	SenderProfiles map[string]SenderProfile         `json:"sender_profiles,omitempty"`
	UserAuth       *model.FeishuUserAuth            `json:"user_auth,omitempty"`     // 旧版单槽；仍写入最近一次个人令牌，供兼容读取
	UserAuths      map[string]*model.FeishuUserAuth `json:"user_auths,omitempty"`    // 按 open_id 保存的个人 user_access_token
	Users          map[string]*model.WorkbenchUser  `json:"users,omitempty"`         // 工作台登录成员（admin / member）
	RemovedUsers   map[string]time.Time             `json:"removed_users,omitempty"` // 被管理员显式移除的 open_id（禁止自动重新加入，管理员手动重新添加后解除）
	Sessions       map[string]*model.Session        `json:"sessions,omitempty"`      // 登录会话，key 为 cookie 中的会话 ID
	BitableFields  []model.BitableField             `json:"bitable_fields"`
	// Tasks 旧版开发清单任务：只在加载时迁移进 ListCaches["dev"] 后清空，不再写入
	Tasks          map[string]*model.Task           `json:"tasks,omitempty"`
	Conversations  map[string]*model.Conversation   `json:"conversations"`
	Messages       map[string][]*model.Message      `json:"messages"`                  // key: conversation_id
	ProjectMembers map[string]model.UserProfileInfo `json:"project_members,omitempty"` // 项目成员及飞书头像缓存
	// DevProfiles 开发者画像（开发机 / Git），key 为 open_id，每个人只读写自己的那份
	DevProfiles        map[string]*model.DeveloperProfile `json:"dev_profiles,omitempty"`
	ProjectDevProfiles map[string]*model.DeveloperProfile `json:"project_dev_profiles,omitempty"`
	// DevDocs 个人凭据私密云文档记录（凭据未变化时复用），key 为 open_id
	DevDocs map[string]*model.DevDocRecord `json:"dev_docs,omitempty"`
	// DevDocRevokedAt 每个人最近一次「重新生成/作废」私密文档的时间：此时间之前发起的会话里带的文档链接已作废，不再当作「最近一次附带」展示
	DevDocRevokedAt map[string]time.Time `json:"dev_doc_revoked_at,omitempty"`
	// ConvTitles 会话自定义标题映射：conversation_id → 标题（≤20 字）；没有记录=沿用默认标题
	ConvTitles map[string]string `json:"conv_titles,omitempty"`
	// ConvPins 每个人自己的置顶：open_id → conversation_id → 置顶时间（Unix 毫秒）
	ConvPins map[string]map[string]int64 `json:"conv_pins,omitempty"`
	// ConvArchives 每个人自己的归档：open_id → conversation_id → 归档时间（Unix 毫秒）
	ConvArchives map[string]map[string]int64 `json:"conv_archives,omitempty"`
	// DriveCacheFolders 每个人的云盘附件缓存文件夹 token：open_id → folder token（兼容保留及应用根目录 token）
	DriveCacheFolders map[string]string `json:"drive_cache_folders,omitempty"`
	// FileDriveCache 会话/项目非图片文件懒转存飞书云盘后的链接缓存：key → url
	FileDriveCache map[string]string `json:"file_drive_cache,omitempty"`
	// WorkspaceLinks 工作区关联：open_id → 范围(conv:<会话ID> / task:<开发项ID>) → 关联列表
	WorkspaceLinks map[string]map[string][]model.WorkspaceLink `json:"workspace_links,omitempty"`
	// ListDefs 可配置清单定义（key=ID）；ListCaches 各清单本地缓存（key=清单 ID）
	ListDefs   map[string]*model.ListDef   `json:"list_defs,omitempty"`
	ListCaches map[string]*model.ListCache `json:"list_caches,omitempty"`
	// AIConfig 通用 AI 能力配置（管理员维护；api_key 只存服务端）
	AIConfig    *model.AIConfig    `json:"ai_config,omitempty"`
	ProxyConfig *model.ProxyConfig `json:"proxy_config,omitempty"`
	// DevDoc 旧版全局单条记录：只在加载时读出并作废（见 discardLegacyDevDocLocked），不再写入
	DevDoc *model.DevDocRecord `json:"dev_doc,omitempty"`
	// PersonalPrompts 个人提示词：open_id → 菜单 ID → 提示词（项目库各存一份）
	PersonalPrompts map[string]map[string]*model.PersonalPrompt `json:"personal_prompts,omitempty"`
	// PersonalSkills 个人 Skill 附件：open_id → 列表（项目库各存一份）
	PersonalSkills map[string][]model.PersonalSkill `json:"personal_skills,omitempty"`
	// ConfigChanges 配置中心的变更记录（新的在后，最多保留 configChangeLimit 条；敏感值已打码）
	ConfigChanges []model.ConfigChange `json:"config_changes,omitempty"`
	// ConversationSnapshots 发起会话瞬间捕获的条目字段 JSON 证据快照（key=conversation_id）
	ConversationSnapshots map[string]*model.ConversationSnapshot `json:"conversation_snapshots,omitempty"`
	// CommPins 每个人在每个项目里要显示的沟通群：project_id → open_id → 按保存顺序排列。
	// 只跟登录人走，不写进项目公共配置，管理员不能替别人改。
	CommPins map[string]map[string][]model.UserCommPin `json:"comm_pins,omitempty"`
	// CommDefaultReads tracks reads before a user saves a personal list.
	CommDefaultReads map[string]map[string]map[string]time.Time `json:"comm_default_reads,omitempty"`
}

// Store 本地 JSON 持久化存储。
// 约定：所有读接口返回深拷贝，调用方修改返回值不会影响内部数据；
// 需要修改数据时必须调用写方法（如 UpdateConversationFn），在写锁内完成修改与落盘。
type Store struct {
	filePath string
	mu       sync.RWMutex
	data     StoreData
}

func NewStore(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	if err := os.Chmod(dataDir, 0o700); err != nil {
		log.Printf("⚠️ 无法将数据目录 %s 权限收紧为 0700: %v", dataDir, err)
	}

	filePath := filepath.Join(dataDir, "workbench_store.json")
	s := &Store{
		filePath: filePath,
		data: StoreData{
			BitableFields:  make([]model.BitableField, 0),
			Conversations:  make(map[string]*model.Conversation),
			Messages:       make(map[string][]*model.Message),
			ProjectMembers: make(map[string]model.UserProfileInfo),
		},
	}

	if err := s.load(); err != nil {
		return nil, err
	}

	return s, nil
}

// SeedDemoDataIfEmpty 本地无任何开发项时灌入演示种子数据（仅应在 mock/离线模式下调用）
func (s *Store) SeedDemoDataIfEmpty() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.data.ListCaches[model.DevListID]; (c != nil && len(c.Records) > 0) || len(s.data.Conversations) > 0 {
		return nil
	}
	s.seedInitialData()
	s.migrateBindingsLocked()
	s.migrateTasksToDevListLocked()
	return s.save()
}

func (s *Store) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			s.ensureMapsLocked()
			if s.ensureSeedLocked() {
				return s.save()
			}
			return nil
		}
		return fmt.Errorf("读取数据文件 %s 失败: %w", s.filePath, err)
	}

	var parsed StoreData
	var parseErr error
	if len(strings.TrimSpace(string(data))) == 0 {
		parseErr = errors.New("数据文件为空")
	} else if err := json.Unmarshal(data, &parsed); err != nil {
		parseErr = err
	}
	if parseErr != nil {
		bak := fmt.Sprintf("%s.bak.%s", s.filePath, time.Now().Format("20060102-150405"))
		if rnErr := os.Rename(s.filePath, bak); rnErr != nil {
			return fmt.Errorf("数据文件 %s 已损坏（%v），且备份失败: %w", s.filePath, parseErr, rnErr)
		}
		return fmt.Errorf("数据文件 %s 已损坏（%v），原文件已备份为 %s；请检查/恢复后再启动（再次启动将使用空库）", s.filePath, parseErr, bak)
	}

	if parsed.BitableFields == nil {
		parsed.BitableFields = make([]model.BitableField, 0)
	}
	if parsed.Conversations == nil {
		parsed.Conversations = make(map[string]*model.Conversation)
	}
	if parsed.Messages == nil {
		parsed.Messages = make(map[string][]*model.Message)
	}
	if parsed.ProjectMembers == nil {
		parsed.ProjectMembers = make(map[string]model.UserProfileInfo)
	}
	s.data = parsed
	s.ensureMapsLocked()
	devMigrated := s.migrateBindingsLocked()
	if s.migrateTasksToDevListLocked() {
		devMigrated = true
	}
	if s.migrateTaskWorkspaceScopesLocked() {
		devMigrated = true
	}
	changed := s.migrateUserAuthLocked()
	if devMigrated {
		if err := s.backupBeforeDevMigrationLocked(data); err != nil {
			return fmt.Errorf("迁移开发清单绑定前备份数据文件失败: %w", err)
		}
		changed = true
	}
	if s.discardLegacyDevDocLocked() {
		changed = true
	}
	if s.ensureSeedLocked() {
		changed = true
	}
	if changed {
		return s.save()
	}
	return nil
}

// save 原子写盘（同目录临时文件 → Sync → Rename，权限 0600）。调用方须持有写锁。
func (s *Store) save() error {
	data, err := json.Marshal(s.data)
	if err != nil {
		log.Printf("❌ 序列化本地数据失败: %v", err)
		return fmt.Errorf("序列化本地数据失败: %w", err)
	}
	if err := writeFileAtomic(s.filePath, data, 0o600); err != nil {
		log.Printf("❌ 本地数据落盘失败 (%s): %v", s.filePath, err)
		return fmt.Errorf("本地数据落盘失败: %w", err)
	}
	return nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	done := false
	defer func() {
		if !done {
			_ = f.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Chmod(perm); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	done = true
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// ---------- 深拷贝工具 ----------

func cloneConversation(c *model.Conversation) *model.Conversation {
	return c.Clone()
}

func cloneMessage(m *model.Message) *model.Message {
	if m == nil {
		return nil
	}
	cp := *m
	cp.MentionOpenIDs = slices.Clone(m.MentionOpenIDs)
	return &cp
}

func cloneMessages(msgs []*model.Message) []*model.Message {
	out := make([]*model.Message, 0, len(msgs))
	for _, m := range msgs {
		if m != nil {
			out = append(out, cloneMessage(m))
		}
	}
	return out
}

func cloneUserAuth(a *model.FeishuUserAuth) *model.FeishuUserAuth {
	if a == nil {
		return nil
	}
	cp := *a
	return &cp
}

func (s *Store) seedInitialData() {
	now := time.Now()

	s.data.BitableFields = []model.BitableField{
		{FieldName: "开发编号", UIType: "Text", IsPrimary: true},
		{FieldName: "任务名称", UIType: "Text"},
		{FieldName: "状态", UIType: "SingleSelect"},
		{FieldName: "优先级", UIType: "SingleSelect"},
		{FieldName: "负责人", UIType: "User"},
		{FieldName: "截止日期", UIType: "DateTime"},
		{FieldName: "所属模块", UIType: "Text"},
		{FieldName: "预估工时", UIType: "Number"},
		{FieldName: "迭代版本", UIType: "Text"},
		{FieldName: "需求描述", UIType: "Text"},
	}

	tasks := []*model.Task{
		{
			ID:                "task_001",
			Code:              "iBPC-DEV-2026-001",
			Title:             "飞书多维表格开发看板实时双向联动",
			Description:       "实现iBPC开发工作台与项目管理多维表格的双向同步机制，支持按负责人精准过滤，状态回写与字段动态映射。",
			Status:            model.StatusInProgress,
			Priority:          "P0",
			Assignee:          "李涛涛",
			AssigneeID:        "ou_c43348da78d122f43dc21302b938e30f",
			Deadline:          now.AddDate(0, 0, 3).Format("2006-01-02"),
			Module:            "iBPC数据集成",
			BitableRecordID:   "rec_demo_001",
			ConversationCount: 2,
			Fields: map[string]interface{}{
				"开发编号": "iBPC-DEV-2026-001",
				"任务名称": "飞书多维表格开发看板实时双向联动",
				"状态":   "进行中",
				"优先级":  "P0",
				"负责人":  "李涛涛",
				"截止日期": now.AddDate(0, 0, 3).Format("2006-01-02"),
				"所属模块": "iBPC数据集成",
				"预估工时": 16,
				"迭代版本": "v2026.10-Sprint2",
				"需求描述": "对接多维表格API，实现开发项拉取与状态自动写回。",
			},
			LastSyncedAt: now,
			CreatedAt:    now.Add(-2 * time.Hour),
			UpdatedAt:    now.Add(-10 * time.Minute),
		},
		{
			ID:                "task_002",
			Code:              "iBPC-DEV-2026-002",
			Title:             "呆呆鸟多轮会话协同与话题编号关联引擎",
			Description:       "一个开发任务需支持关联多个呆呆鸟conversation，在飞书群话题中带上规范开发编号，并在Web界面支持沉浸式对话。",
			Status:            model.StatusReview,
			Priority:          "P0",
			Assignee:          "李涛涛",
			AssigneeID:        "ou_c43348da78d122f43dc21302b938e30f",
			Deadline:          now.AddDate(0, 0, 5).Format("2006-01-02"),
			Module:            "智能协同",
			BitableRecordID:   "rec_demo_002",
			ConversationCount: 1,
			Fields: map[string]interface{}{
				"开发编号": "iBPC-DEV-2026-002",
				"任务名称": "呆呆鸟多轮会话协同与话题编号关联引擎",
				"状态":   "联调中",
				"优先级":  "P0",
				"负责人":  "李涛涛",
				"截止日期": now.AddDate(0, 0, 5).Format("2006-01-02"),
				"所属模块": "智能协同",
				"预估工时": 24,
				"迭代版本": "v2026.10-Sprint2",
				"需求描述": "开发任务关联多个独立群话题会话，隔离上下文。",
			},
			LastSyncedAt: now,
			CreatedAt:    now.Add(-5 * time.Hour),
			UpdatedAt:    now.Add(-15 * time.Minute),
		},
		{
			ID:                "task_003",
			Code:              "iBPC-DEV-2026-003",
			Title:             "工时与交付效能分析看板与报表导出",
			Description:       "结合飞书知识库与各任务流转节点，自动统计开发周期、联调耗时以及自动化测试覆盖率指标。",
			Status:            model.StatusPending,
			Priority:          "P1",
			Assignee:          "李涛涛",
			AssigneeID:        "ou_c43348da78d122f43dc21302b938e30f",
			Deadline:          now.AddDate(0, 0, 10).Format("2006-01-02"),
			Module:            "报表中心",
			BitableRecordID:   "rec_demo_003",
			ConversationCount: 0,
			Fields: map[string]interface{}{
				"开发编号": "iBPC-DEV-2026-003",
				"任务名称": "工时与交付效能分析看板与报表导出",
				"状态":   "待开发",
				"优先级":  "P1",
				"负责人":  "李涛涛",
				"截止日期": now.AddDate(0, 0, 10).Format("2006-01-02"),
				"所属模块": "报表中心",
				"预估工时": 12,
				"迭代版本": "v2026.11-Sprint1",
				"需求描述": "自动汇总研发效能与工时数据。",
			},
			LastSyncedAt: now,
			CreatedAt:    now.Add(-24 * time.Hour),
			UpdatedAt:    now.Add(-24 * time.Hour),
		},
		{
			ID:                "task_004",
			Code:              "iBPC-DEV-2026-004",
			Title:             "微服务接口高并发限流与熔断降级方案",
			Description:       "针对高频轮询与大文件上传场景，提供令牌桶限流及基于Redis的分布式分布式熔断策略。",
			Status:            model.StatusDone,
			Priority:          "P2",
			Assignee:          "张工",
			Deadline:          now.AddDate(0, 0, -2).Format("2006-01-02"),
			Module:            "iBPC网关",
			BitableRecordID:   "rec_demo_004",
			ConversationCount: 0,
			Fields: map[string]interface{}{
				"开发编号": "iBPC-DEV-2026-004",
				"任务名称": "微服务接口高并发限流与熔断降级方案",
				"状态":   "已完成",
				"优先级":  "P2",
				"负责人":  "张工",
				"截止日期": now.AddDate(0, 0, -2).Format("2006-01-02"),
				"所属模块": "iBPC网关",
				"预估工时": 8,
				"迭代版本": "v2026.10-Sprint1",
				"需求描述": "网关级流量控制与熔断降级。",
			},
			LastSyncedAt: now,
			CreatedAt:    now.Add(-48 * time.Hour),
			UpdatedAt:    now.Add(-2 * time.Hour),
		},
	}

	s.data.Tasks = map[string]*model.Task{}
	for _, t := range tasks {
		s.data.Tasks[t.ID] = t
	}

	conv1 := &model.Conversation{
		ID:            "conv_001_1",
		TaskID:        "task_001",
		TaskCode:      "iBPC-DEV-2026-001",
		Title:         "多维表格双向同步协议与错误重试设计",
		RootMessageID: "om_seed_root_001",
		ChatID:        "oc_e51eed226f2b9ff50eae48c6a8c53981",
		Status:        "active",
		MessageCount:  3,
		LastMessageAt: now.Add(-10 * time.Minute),
		CreatedAt:     now.Add(-2 * time.Hour),
		UpdatedAt:     now.Add(-10 * time.Minute),
	}
	s.data.Conversations[conv1.ID] = conv1

	conv2 := &model.Conversation{
		ID:            "conv_001_2",
		TaskID:        "task_001",
		TaskCode:      "iBPC-DEV-2026-001",
		Title:         "多维表格字段动态映射配置结构评审",
		RootMessageID: "om_seed_root_002",
		ChatID:        "oc_e51eed226f2b9ff50eae48c6a8c53981",
		Status:        "active",
		MessageCount:  2,
		LastMessageAt: now.Add(-30 * time.Minute),
		CreatedAt:     now.Add(-1 * time.Hour),
		UpdatedAt:     now.Add(-30 * time.Minute),
	}
	s.data.Conversations[conv2.ID] = conv2

	s.data.Messages[conv1.ID] = []*model.Message{
		{
			ID:             "msg_001",
			ConversationID: conv1.ID,
			TaskCode:       conv1.TaskCode,
			SenderType:     "user",
			SenderName:     "李涛涛",
			MsgType:        "text",
			Content:        "【iBPC开发任务发起】\n开发编号: iBPC-DEV-2026-001\n会话主题: 多维表格双向同步协议与错误重试设计\n\n@呆呆鸟 请评估如果多维表格接口由于 QPS 超限返回 HTTP 429 时，客户端最优的退避重试算法是什么？",
			CreatedAt:      now.Add(-2 * time.Hour),
		},
		{
			ID:             "msg_002",
			ConversationID: conv1.ID,
			TaskCode:       conv1.TaskCode,
			SenderType:     "bot",
			SenderName:     "呆呆鸟",
			MsgType:        "interactive",
			IsCard:         true,
			CardTemplate:   "blue",
			Content:        "🤖 **呆呆鸟已接单**\n\n针对开发任务 `iBPC-DEV-2026-001` 的多维表格对接，建议采用**带抖动的指数退避策略 (Exponential Backoff with Full Jitter)**：\n\n```go\nbackoff := min(baseInterval * math.Pow(2, attempt), maxInterval)\nsleep := rand.Float64() * backoff\n```\n\n这样能平滑飞书 Open API 限流高峰，避免羊群效应。",
			Thinking:       "分析飞书开放平台 QPS 频率限制（默认 5-10 QPS），权衡退避策略。",
			CreatedAt:      now.Add(-115 * time.Minute),
		},
	}
}

func (s *Store) SaveBitableFields(fields []model.BitableField) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	previous := s.data.BitableFields
	s.data.BitableFields = cloneBitableFields(fields)
	if err := s.save(); err != nil {
		s.data.BitableFields = previous
		return err
	}
	return nil
}

func (s *Store) GetBitableFields() []model.BitableField {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.data.BitableFields) == 0 {
		return []model.BitableField{
			{FieldName: "开发编号", UIType: "Text", IsPrimary: true},
			{FieldName: "任务名称", UIType: "Text"},
			{FieldName: "状态", UIType: "SingleSelect"},
			{FieldName: "优先级", UIType: "SingleSelect"},
			{FieldName: "负责人", UIType: "User"},
			{FieldName: "截止日期", UIType: "DateTime"},
			{FieldName: "所属模块", UIType: "Text"},
		}
	}
	return cloneBitableFields(s.data.BitableFields)
}

func cloneBitableFields(fields []model.BitableField) []model.BitableField {
	out := slices.Clone(fields)
	for i := range out {
		out[i].Options = slices.Clone(out[i].Options)
		out[i].OptionIDs = maps.Clone(out[i].OptionIDs)
	}
	return out
}

// migrateBindingsLocked 旧版开发项绑定（task_id / task_ids）迁移进 source_items（list_id="dev"）。
// 只改内存，由调用方落盘。调用方须持有写锁。返回是否改动了开发清单绑定。
func (s *Store) migrateBindingsLocked() bool {
	devChanged := false
	for _, c := range s.data.Conversations {
		if c == nil {
			continue
		}
		legacy := len(c.TaskIDs) > 0 || strings.TrimSpace(c.TaskID) != "" || strings.TrimSpace(c.TaskCode) != ""
		c.NormalizeBinding()
		c.NormalizeSources()
		if legacy {
			devChanged = true
		}
	}
	return devChanged
}

// backupBeforeDevMigrationLocked 开发清单绑定首次镜像进 source_items 前，把原数据文件复制一份 <file>.bak-q48（已存在则不覆盖）。
func (s *Store) backupBeforeDevMigrationLocked(raw []byte) error {
	bak := s.filePath + ".bak-q48"
	if _, err := os.Stat(bak); err == nil {
		return nil
	}
	return writeFileAtomic(bak, raw, 0o600)
}

// convViewLocked 生成会话的只读副本（补齐消息数与发起人头像），不修改共享数据。调用方须持有读锁或写锁。
func (s *Store) convViewLocked(c *model.Conversation) *model.Conversation {
	cp := cloneConversation(c)
	cp.CustomTitle = s.data.ConvTitles[c.ID]
	// Archived / ArchivedAt 是按登录人填充的视图字段，不入库、不从会话本体带出。
	cp.Archived = false
	cp.ArchivedAt = 0
	if n := len(s.data.Messages[c.ID]); n > 0 {
		cp.MessageCount = n
	}
	s.enrichConversation(cp)
	return cp
}

// sortConvsByLastMessage 有新消息的会话排在最前，其余按最后发言时间倒序
func sortConvsByLastMessage(result []*model.Conversation) {
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].HasNew != result[j].HasNew {
			return result[i].HasNew
		}
		if result[i].LastMessageAt.Equal(result[j].LastMessageAt) {
			return result[i].ID < result[j].ID
		}
		return result[i].LastMessageAt.After(result[j].LastMessageAt)
	})
}

// GetConversationsBySource 关联了某个清单条目的会话（返回副本，按最后发言倒序）
func (s *Store) GetConversationsBySource(listID, recordID string) []*model.Conversation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*model.Conversation, 0)
	if strings.TrimSpace(listID) == "" || strings.TrimSpace(recordID) == "" {
		return result
	}
	for _, c := range s.data.Conversations {
		if c.HasSource(listID, recordID) {
			result = append(result, s.convViewLocked(c))
		}
	}
	sortConvsByLastMessage(result)
	return result
}

func (s *Store) GetGeneralConversations() []*model.Conversation {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]*model.Conversation, 0)
	for _, c := range s.data.Conversations {
		if !c.HasBinding() {
			result = append(result, s.convViewLocked(c))
		}
	}
	sortConvsByLastMessage(result)
	return result
}

func (s *Store) GetAllConversations() []*model.Conversation {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]*model.Conversation, 0, len(s.data.Conversations))
	for _, c := range s.data.Conversations {
		result = append(result, s.convViewLocked(c))
	}
	sortConvsByLastMessage(result)
	return result
}

// GetRawConversations 全部会话的原始副本（不补发起人/头像，按 ID 排序），供同步多维表格使用
func (s *Store) GetRawConversations() []*model.Conversation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*model.Conversation, 0, len(s.data.Conversations))
	for _, c := range s.data.Conversations {
		out = append(out, cloneConversation(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) GetConversationByID(convID string) *model.Conversation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if c, ok := s.data.Conversations[convID]; ok {
		return s.convViewLocked(c)
	}
	return nil
}

func (s *Store) findConvByRootOrThreadLocked(rootID, threadID string) *model.Conversation {
	if rootID != "" {
		for _, c := range s.data.Conversations {
			if c.RootMessageID == rootID {
				return c
			}
		}
	}
	if threadID != "" {
		for _, c := range s.data.Conversations {
			if c.ThreadID == threadID {
				return c
			}
		}
	}
	return nil
}

func (s *Store) GetConversationByRootID(rootID string) *model.Conversation {
	if rootID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if c := s.findConvByRootOrThreadLocked(rootID, ""); c != nil {
		return s.convViewLocked(c)
	}
	return nil
}

func (s *Store) GetConversationByThreadID(threadID string) *model.Conversation {
	if threadID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if c := s.findConvByRootOrThreadLocked("", threadID); c != nil {
		return s.convViewLocked(c)
	}
	return nil
}

// UpdateConversation 整体替换会话（保存的是副本）。
// 注意：基于旧读取结果整体回写可能覆盖并发修改，优先使用 UpdateConversationFn。
func (s *Store) UpdateConversation(conv *model.Conversation) error {
	if conv == nil {
		return errors.New("会话为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := cloneConversation(conv)
	stored.NormalizeBinding()
	stored.UpdatedAt = time.Now()
	previous, existed := s.data.Conversations[stored.ID]
	s.data.Conversations[stored.ID] = stored
	if err := s.save(); err != nil {
		if existed {
			s.data.Conversations[stored.ID] = previous
		} else {
			delete(s.data.Conversations, stored.ID)
		}
		return err
	}
	return nil
}

// UpdateConversationFn 在写锁内修改会话并落盘（fn 拿到的是待写入的副本，只能在 fn 内使用，不可外泄引用；落盘失败时回滚）
func (s *Store) UpdateConversationFn(convID string, fn func(c *model.Conversation)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.data.Conversations[convID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrConversationNotFound, convID)
	}
	updated := cloneConversation(c)
	fn(updated)
	updated.NormalizeBinding()
	updated.ID = c.ID // 不允许修改主键
	updated.UpdatedAt = time.Now()
	s.data.Conversations[convID] = updated
	if err := s.save(); err != nil {
		s.data.Conversations[convID] = c
		return err
	}
	return nil
}

// ConversationBatch 批量修改会话的事务句柄，仅在 BatchConversations 的回调内有效
type ConversationBatch struct {
	s       *Store
	changed bool
}

// FindByRootOrThread 按根消息 ID 或话题 ID 查找会话，返回内部对象（仅可在回调内修改）
func (b *ConversationBatch) FindByRootOrThread(rootID, threadID string) *model.Conversation {
	return b.s.findConvByRootOrThreadLocked(rootID, threadID)
}

// Add 新增会话（保存副本；LastMessageAt 为零值时取当前时间）
func (b *ConversationBatch) Add(conv *model.Conversation) {
	if conv == nil || conv.ID == "" {
		return
	}
	stored := cloneConversation(conv)
	stored.NormalizeBinding()
	now := time.Now()
	if stored.CreatedAt.IsZero() {
		stored.CreatedAt = now
	}
	if stored.LastMessageAt.IsZero() {
		stored.LastMessageAt = now
	}
	stored.UpdatedAt = now
	b.s.data.Conversations[stored.ID] = stored
	b.changed = true
}

// Get 按会话 ID 取内部对象（仅可在回调内修改；不存在返回 nil）
func (b *ConversationBatch) Get(convID string) *model.Conversation {
	return b.s.data.Conversations[convID]
}

// MarkChanged 标记有修改，回调结束后落盘
func (b *ConversationBatch) MarkChanged() {
	b.changed = true
}

// BatchConversations 在写锁内批量修改会话，全部完成后只落盘一次
func (s *Store) BatchConversations(fn func(b *ConversationBatch)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data.Conversations
	working := make(map[string]*model.Conversation, len(previous))
	for id, conv := range previous {
		working[id] = cloneConversation(conv)
	}
	s.data.Conversations = working
	committed := false
	defer func() {
		if !committed {
			s.data.Conversations = previous
		}
	}()
	b := &ConversationBatch{s: s}
	fn(b)
	if !b.changed {
		return nil
	}
	if err := s.save(); err != nil {
		return err
	}
	committed = true
	return nil
}

// SaveConversationMessages 整体替换会话消息（保存副本）。拉取飞书消息请使用 MergeConversationMessages。
func (s *Store) SaveConversationMessages(convID string, msgs []*model.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, existed := s.data.Messages[convID]
	conv := s.data.Conversations[convID]
	stored := cloneMessages(msgs)
	for _, msg := range stored {
		msg.CreatedAt = msg.CreatedAt.Truncate(time.Millisecond)
	}
	s.data.Messages[convID] = stored
	if c, ok := s.data.Conversations[convID]; ok {
		updated := cloneConversation(c)
		updated.MessageCount = len(stored)
		if len(stored) > 0 {
			updated.LastMessageAt = stored[len(stored)-1].CreatedAt
		}
		s.data.Conversations[convID] = updated
	}
	if err := s.save(); err != nil {
		s.restoreMessagesLocked(convID, previous, existed, conv)
		return err
	}
	return nil
}

func (s *Store) restoreMessagesLocked(convID string, previous []*model.Message, existed bool, conv *model.Conversation) {
	if existed {
		s.data.Messages[convID] = previous
	} else {
		delete(s.data.Messages, convID)
	}
	if conv != nil {
		s.data.Conversations[convID] = conv
	}
}

// MergeConversationMessages 把从飞书拉取的消息与本地消息合并：
// 按 FeishuMsgID 去重（远端版本优先），保留本地没有 FeishuMsgID 的消息（系统通知、模拟回复、发送失败兜底等）
// 以及远端本次未返回的本地消息，最终按 CreatedAt 排序。返回合并后的副本。
func (s *Store) MergeConversationMessages(convID string, remote []*model.Message) ([]*model.Message, error) {
	merged, _, err := s.MergeConversationMessagesWithChange(convID, remote, false)
	return merged, err
}

// MergeConversationMessagesWithChange 返回最近一条有变更的消息 ID。事件入库时只给新增消息标未读。
func (s *Store) MergeConversationMessagesWithChange(convID string, remote []*model.Message, fromEvent bool) ([]*model.Message, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	local, existed := s.data.Messages[convID]
	merged := make([]*model.Message, 0, len(local)+len(remote))
	remoteIdx := make(map[string]int, len(remote))
	for _, m := range remote {
		if m == nil {
			continue
		}
		cp := cloneMessage(m)
		cp.ConversationID = convID
		cp.CreatedAt = cp.CreatedAt.Truncate(time.Millisecond)
		if cp.FeishuMsgID == "" {
			cp.FeishuMsgID = cp.ID // 飞书解析出的消息 ID 即 message_id
		}
		if cp.FeishuMsgID == "" {
			continue // 无法去重的远端消息直接忽略，避免每次轮询重复追加
		}
		if i, dup := remoteIdx[cp.FeishuMsgID]; dup {
			merged[i] = cp
			continue
		}
		remoteIdx[cp.FeishuMsgID] = len(merged)
		merged = append(merged, cp)
	}
	for _, m := range local {
		if m == nil {
			continue
		}
		if m.FeishuMsgID != "" {
			if _, ok := remoteIdx[m.FeishuMsgID]; ok {
				continue // 远端已有同一条消息
			}
		}
		cp := cloneMessage(m)
		cp.CreatedAt = cp.CreatedAt.Truncate(time.Millisecond)
		merged = append(merged, cp)
	}
	// 同一毫秒的消息按本地顺序保留，避免增量页与全量页的顺序差异触发落盘。
	localOrder := make(map[string]int, len(local))
	for i, m := range local {
		if m != nil {
			localOrder[m.ID] = i + 1
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		left, right := merged[i], merged[j]
		if !left.CreatedAt.Equal(right.CreatedAt) {
			return left.CreatedAt.Before(right.CreatedAt)
		}
		return localOrder[left.ID] > 0 && (localOrder[right.ID] == 0 || localOrder[left.ID] < localOrder[right.ID])
	})

	var changedID string
	var added bool
	var localRemoteAt time.Time
	for _, m := range local {
		if m != nil && m.FeishuMsgID != "" && m.CreatedAt.After(localRemoteAt) {
			localRemoteAt = m.CreatedAt
		}
	}
	messagesChanged := len(merged) != len(local)
	for i, m := range merged {
		if i >= len(local) || !sameStoredMessage(local[i], m) {
			messagesChanged = true
		}
		pos := localOrder[m.ID]
		if pos == 0 || !sameStoredMessage(local[pos-1], m) {
			changedID = m.ID
			added = added || pos == 0 && m.FeishuMsgID != ""
		}
	}

	oldConv := s.data.Conversations[convID]
	convChanged := false
	if c := oldConv; c != nil {
		updated := cloneConversation(c)
		updated.MessageCount = len(merged)
		if len(merged) > 0 {
			if last := merged[len(merged)-1].CreatedAt; last.After(updated.LastMessageAt) {
				updated.LastMessageAt = last
			}
		}
		// 记录已拉到的飞书最新消息，供低频新消息检查比对（拉全量即视为已读，清除新消息标记）
		for i := len(merged) - 1; i >= 0; i-- {
			if merged[i].FeishuMsgID != "" {
				updated.RemoteLatestMsgID = merged[i].FeishuMsgID
				updated.RemoteLatestAt = merged[i].CreatedAt
				break
			}
		}
		updated.HasNew = fromEvent && (c.HasNew || added)
		// 旧会话首次遇到推送时保留原来的历史游标，避免漏掉断线期间的消息。
		if fromEvent && added && updated.HistoryCursorMS == 0 && !c.HistoryPending {
			if localRemoteAt.IsZero() || c.RemoteLatestMsgID == "" {
				updated.HistoryPending = true
			} else {
				updated.HistoryCursorMS = localRemoteAt.UnixMilli()
			}
		} else if !fromEvent && len(remoteIdx) > 0 && (c.HistoryPending || c.HistoryCursorMS != 0) {
			updated.HistoryPending = false
			for _, m := range remote {
				if m != nil && (m.ID != "" || m.FeishuMsgID != "") && !m.CreatedAt.IsZero() {
					updated.HistoryCursorMS = max(updated.HistoryCursorMS, m.CreatedAt.UnixMilli())
				}
			}
		}
		convChanged = updated.MessageCount != c.MessageCount ||
			!updated.LastMessageAt.Equal(c.LastMessageAt) ||
			updated.RemoteLatestMsgID != c.RemoteLatestMsgID ||
			!updated.RemoteLatestAt.Equal(c.RemoteLatestAt) || updated.HasNew != c.HasNew ||
			updated.HistoryPending != c.HistoryPending || updated.HistoryCursorMS != c.HistoryCursorMS
		if convChanged {
			s.data.Conversations[convID] = updated
		}
	}
	if !messagesChanged && !convChanged {
		return cloneMessages(local), "", nil
	}
	if messagesChanged {
		s.data.Messages[convID] = merged
	}
	if err := s.save(); err != nil {
		s.restoreMessagesLocked(convID, local, existed, oldConv)
		return cloneMessages(local), "", err
	}
	return cloneMessages(merged), changedID, nil
}

func sameStoredMessage(a, b *model.Message) bool {
	if a == nil || b == nil {
		return a == b
	}
	if !a.CreatedAt.Equal(b.CreatedAt) || !slices.Equal(a.MentionOpenIDs, b.MentionOpenIDs) {
		return false
	}
	return a.ID == b.ID &&
		a.ConversationID == b.ConversationID &&
		a.TaskCode == b.TaskCode &&
		a.FeishuMsgID == b.FeishuMsgID &&
		a.ReplyTo == b.ReplyTo &&
		a.SenderID == b.SenderID &&
		a.SenderType == b.SenderType &&
		a.SenderName == b.SenderName &&
		a.SenderAvatar == b.SenderAvatar &&
		a.MsgType == b.MsgType &&
		a.Content == b.Content &&
		a.Thinking == b.Thinking &&
		a.IsCard == b.IsCard &&
		a.CardTemplate == b.CardTemplate
}

// ClearConversationNew 清除会话的「有新消息」标记（打开会话时调用）；本来就没有标记时不落盘
func (s *Store) ClearConversationNew(convID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.data.Conversations[convID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrConversationNotFound, convID)
	}
	if !c.HasNew {
		return nil
	}
	updated := cloneConversation(c)
	updated.HasNew = false
	s.data.Conversations[convID] = updated
	if err := s.save(); err != nil {
		s.data.Conversations[convID] = c
		return err
	}
	return nil
}

// RemoteLatest 低频检查得到的某个会话在飞书话题中的最新一条消息
type RemoteLatest struct {
	ConvID string
	MsgID  string
	At     time.Time
}

// ApplyRemoteLatest 在写锁内把低频检查结果写回会话，返回新标记为「有新消息」的会话 ID。规则：
//   - 最新消息 ID 与上次记录相同：无变化；
//   - 本地已有该消息（按 FeishuMsgID）或其时间不晚于本地最新消息：只更新记录，不标记；
//   - 首次检查且本地从未拉取过飞书消息：只记录基线，不标记（避免首次启动全部变红）；
//   - 其余情况标记 HasNew，并把 LastMessageAt 推进到该消息时间（列表按活跃度排序）。
//
// 全部处理完只落盘一次，落盘失败时回滚。
func (s *Store) ApplyRemoteLatest(items []RemoteLatest) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev := make(map[string]*model.Conversation)
	var flagged []string
	for _, it := range items {
		if it.MsgID == "" {
			continue
		}
		c, ok := s.data.Conversations[it.ConvID]
		if !ok || c.RemoteLatestMsgID == it.MsgID {
			continue
		}
		knownLocal := false
		fetchedBefore := c.RemoteLatestMsgID != ""
		var localLatest time.Time
		for _, m := range s.data.Messages[it.ConvID] {
			if m == nil {
				continue
			}
			if m.FeishuMsgID != "" {
				fetchedBefore = true
				if m.FeishuMsgID == it.MsgID {
					knownLocal = true
				}
			}
			if at := m.CreatedAt.Truncate(time.Millisecond); at.After(localLatest) {
				localLatest = at
			}
		}
		isNew := fetchedBefore && !knownLocal && (it.At.IsZero() || it.At.After(localLatest))

		if _, saved := prev[it.ConvID]; !saved {
			prev[it.ConvID] = c
		}
		updated := cloneConversation(c)
		updated.RemoteLatestMsgID = it.MsgID
		updated.RemoteLatestAt = it.At
		if isNew {
			if !updated.HasNew {
				flagged = append(flagged, it.ConvID)
			}
			updated.HasNew = true
		}
		if it.At.After(updated.LastMessageAt) {
			updated.LastMessageAt = it.At
		}
		s.data.Conversations[it.ConvID] = updated
	}
	if len(prev) == 0 {
		return nil, nil
	}
	if err := s.save(); err != nil {
		for id, c := range prev {
			s.data.Conversations[id] = c
		}
		return nil, err
	}
	return flagged, nil
}

// AddConversation 新增会话（保存副本）；落盘失败时回滚内存插入
func (s *Store) AddConversation(conv *model.Conversation) error {
	if conv == nil || conv.ID == "" {
		return errors.New("会话 ID 为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if conv.CreatedAt.IsZero() {
		conv.CreatedAt = now
	}
	conv.UpdatedAt = now
	if conv.LastMessageAt.IsZero() {
		conv.LastMessageAt = now
	}

	prev, existed := s.data.Conversations[conv.ID]
	stored := cloneConversation(conv)
	stored.NormalizeBinding()
	s.data.Conversations[conv.ID] = stored
	if err := s.save(); err != nil {
		if existed {
			s.data.Conversations[conv.ID] = prev
		} else {
			delete(s.data.Conversations, conv.ID)
		}
		return err
	}
	return nil
}

// GetMessagesByConversationID 返回会话消息副本
func (s *Store) GetMessagesByConversationID(convID string) []*model.Message {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return cloneMessages(s.data.Messages[convID])
}

// AddMessage 追加消息并更新会话统计；落盘失败时同时回滚消息和会话。
func (s *Store) AddMessage(msg *model.Message) error {
	if msg == nil {
		return errors.New("消息为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	stored := cloneMessage(msg)
	if stored.CreatedAt.IsZero() {
		stored.CreatedAt = time.Now()
	}
	stored.CreatedAt = stored.CreatedAt.Truncate(time.Millisecond)
	convID := stored.ConversationID
	previous, existed := s.data.Messages[convID]
	s.data.Messages[convID] = append(previous, stored)

	conv := s.data.Conversations[convID]
	if conv != nil {
		updated := cloneConversation(conv)
		if stored.CreatedAt.After(updated.LastMessageAt) {
			updated.LastMessageAt = stored.CreatedAt
		}
		updated.UpdatedAt = time.Now()
		updated.MessageCount = len(s.data.Messages[convID])
		s.data.Conversations[convID] = updated
	}
	if err := s.save(); err != nil {
		s.restoreMessagesLocked(convID, previous, existed, conv)
		return err
	}
	return nil
}

// GetUserAuth 获取持久化的飞书个人身份授权（副本）
func (s *Store) GetUserAuth() *model.FeishuUserAuth {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneUserAuth(s.data.UserAuth)
}

// SaveUserAuth 持久化保存飞书个人身份授权（保存副本）。
// 有 open_id 时写入按用户索引的 user_auths，避免多人共用一条令牌。
// 旧版单槽 user_auth 只保留给种子管理员（或本来就属于该用户的那条）：
// 以前它会变成「最近一次保存授权的任何人」，导致别人的令牌被当成默认身份、也会被误删。
func (s *Store) SaveUserAuth(auth *model.FeishuUserAuth) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveUserAuthLocked(auth)
}

// SaveRefreshedUserAuth only updates the authorization that started the refresh.
// A concurrent OAuth callback may already have replaced it with a new grant.
func (s *Store) SaveRefreshedUserAuth(auth *model.FeishuUserAuth) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if auth == nil {
		return nil
	}
	current := s.data.UserAuths[auth.OpenID]
	if current == nil && s.data.UserAuth != nil && s.data.UserAuth.OpenID == auth.OpenID {
		current = s.data.UserAuth
	}
	if current == nil || !current.AuthorizedAt.Equal(auth.AuthorizedAt) {
		return nil
	}
	return s.saveUserAuthLocked(auth)
}

func (s *Store) saveUserAuthLocked(auth *model.FeishuUserAuth) error {
	s.ensureMapsLocked()
	previousSlot := s.data.UserAuth
	cp := cloneUserAuth(auth)
	if cp == nil {
		s.data.UserAuth = nil
		if err := s.save(); err != nil {
			s.data.UserAuth = previousSlot
			return err
		}
		return nil
	}
	previous := s.data.UserAuths[cp.OpenID]
	if cp.OpenID != "" {
		s.data.UserAuths[cp.OpenID] = cloneUserAuth(cp)
	}
	legacyOwner := ""
	if s.data.UserAuth != nil {
		legacyOwner = s.data.UserAuth.OpenID
	}
	if cp.OpenID == "" || cp.OpenID == model.SeedAdminOpenID || (legacyOwner != "" && legacyOwner == cp.OpenID) {
		s.data.UserAuth = cp
	}
	if err := s.save(); err != nil {
		s.data.UserAuth = previousSlot
		if previous == nil {
			delete(s.data.UserAuths, cp.OpenID)
		} else {
			s.data.UserAuths[cp.OpenID] = previous
		}
		return err
	}
	return nil
}

// ClearUserAuth 解除并清除当前单槽个人身份授权，以及该 open_id 的索引条目。
func (s *Store) ClearUserAuth() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	slot := s.data.UserAuth
	if slot == nil {
		return nil
	}
	indexed := s.data.UserAuths[slot.OpenID]
	delete(s.data.UserAuths, slot.OpenID)
	s.data.UserAuth = nil
	if err := s.save(); err != nil {
		s.data.UserAuth = slot
		if indexed != nil {
			s.data.UserAuths[slot.OpenID] = indexed
		}
		return err
	}
	return nil
}

// SaveProjectMembers 保存项目成员及飞书头像缓存
func (s *Store) SaveProjectMembers(members map[string]model.UserProfileInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	previous := s.data.ProjectMembers
	s.data.ProjectMembers = maps.Clone(previous)
	if s.data.ProjectMembers == nil {
		s.data.ProjectMembers = make(map[string]model.UserProfileInfo)
	}
	maps.Copy(s.data.ProjectMembers, members)
	if err := s.save(); err != nil {
		s.data.ProjectMembers = previous
		return err
	}
	return nil
}

// GetProjectMembers 获取所有缓存的项目成员
func (s *Store) GetProjectMembers() map[string]model.UserProfileInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()

	res := make(map[string]model.UserProfileInfo)
	for k, v := range s.data.ProjectMembers {
		res[k] = v
	}
	return res
}

// getUserAvatarLocked 在持有锁时内部获取指定用户姓名或 Open ID 的飞书头像 URL
func (s *Store) getUserAvatarLocked(nameOrID string) string {
	nameOrID = strings.TrimSpace(nameOrID)
	if nameOrID == "" {
		return ""
	}

	// 1. 呆呆鸟特殊处理
	if nameOrID == "呆呆鸟" || nameOrID == "bot" {
		return "https://s1-imfile.feishucdn.com/static-resource/v1/v3_0013i_62c3c241-fd87-4e38-be56-05b699bf1b2g~?image_size=100x100&cut_type=&quality=&format=jpeg&sticker_format=.webp"
	}

	// 2. 从当前已授权用户信息中匹配
	if s.data.UserAuth != nil && s.data.UserAuth.AvatarURL != "" {
		if s.data.UserAuth.Name == nameOrID || s.data.UserAuth.OpenID == nameOrID {
			return s.data.UserAuth.AvatarURL
		}
	}

	// 3. 按姓名或 Open ID 从项目成员缓存中匹配
	if m, ok := s.data.ProjectMembers[nameOrID]; ok && m.AvatarURL != "" {
		return m.AvatarURL
	}
	for k, m := range s.data.ProjectMembers {
		if m.AvatarURL != "" && projectMemberMatches(k, m, nameOrID) {
			return m.AvatarURL
		}
	}

	return ""
}

func projectMemberMatches(key string, member model.UserProfileInfo, nameOrID string) bool {
	return member.OpenID == nameOrID || member.Name == nameOrID || strings.EqualFold(key, nameOrID)
}

// GetUserAvatar 获取指定用户姓名或 Open ID 的飞书头像 URL
func (s *Store) GetUserAvatar(nameOrID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getUserAvatarLocked(nameOrID)
}

// GetProjectMember 获取指定人员的信息对象
func (s *Store) GetProjectMember(nameOrID string) *model.UserProfileInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()

	nameOrID = strings.TrimSpace(nameOrID)
	if nameOrID == "" {
		return nil
	}

	if s.data.ProjectMembers != nil {
		if m, ok := s.data.ProjectMembers[nameOrID]; ok {
			cp := m
			return &cp
		}
		for k, m := range s.data.ProjectMembers {
			if projectMemberMatches(k, m, nameOrID) {
				cp := m
				return &cp
			}
		}
	}
	return nil
}

// enrichConversation 自动根据归属逻辑补齐话题发起人/责任人及头像
func (s *Store) enrichConversation(c *model.Conversation) {
	if c == nil {
		return
	}

	// 如果自身没有 CreatorName，从会话第一条用户消息反推
	if c.CreatorName == "" {
		if msgs, ok := s.data.Messages[c.ID]; ok && len(msgs) > 0 {
			for _, m := range msgs {
				if m.SenderType == "user" && m.SenderName != "" {
					c.CreatorName = m.SenderName
					if c.CreatorAvatar == "" {
						c.CreatorAvatar = m.SenderAvatar
					}
					break
				}
			}
		}
	}

	if c.CreatorAvatar == "" {
		c.CreatorAvatar = s.getUserAvatarLocked(c.CreatorID)
	}
	if c.CreatorAvatar == "" {
		c.CreatorAvatar = s.getUserAvatarLocked(c.CreatorName)
	}
}

// SetConvTitle 设置会话自定义标题；空串=清除（恢复默认标题）。
func (s *Store) SetConvTitle(convID, title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Conversations[convID] == nil {
		return fmt.Errorf("会话不存在: %s", convID)
	}
	if title == "" {
		old, ok := s.data.ConvTitles[convID]
		if !ok {
			return nil
		}
		delete(s.data.ConvTitles, convID)
		if err := s.save(); err != nil {
			s.data.ConvTitles[convID] = old
			return err
		}
		return nil
	}
	if s.data.ConvTitles == nil {
		s.data.ConvTitles = map[string]string{}
	}
	old, existed := s.data.ConvTitles[convID]
	s.data.ConvTitles[convID] = title
	if err := s.save(); err != nil {
		if existed {
			s.data.ConvTitles[convID] = old
		} else {
			delete(s.data.ConvTitles, convID)
		}
		return err
	}
	return nil
}

// SetConvPin 置顶 / 取消置顶（每人独立）。重复置顶不改变原置顶时间。
func (s *Store) SetConvPin(openID, convID string, pinned bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Conversations[convID] == nil {
		return fmt.Errorf("会话不存在: %s", convID)
	}
	old := s.data.ConvPins[openID]
	_, wasPinned := old[convID]
	if pinned == wasPinned {
		return nil
	}
	next := maps.Clone(old)
	if pinned {
		if next == nil {
			next = make(map[string]int64)
		}
		next[convID] = time.Now().UnixMilli()
	} else {
		delete(next, convID)
	}
	previous := s.data.ConvPins
	s.data.ConvPins = maps.Clone(previous)
	if s.data.ConvPins == nil {
		s.data.ConvPins = make(map[string]map[string]int64)
	}
	if len(next) == 0 {
		delete(s.data.ConvPins, openID)
	} else {
		s.data.ConvPins[openID] = next
	}
	if err := s.save(); err != nil {
		s.data.ConvPins = previous
		return err
	}
	return nil
}

// GetConvPins 返回某人的置顶表（拷贝），已不存在的会话会被剔除。
func (s *Store) GetConvPins(openID string) map[string]int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]int64{}
	for id, t := range s.data.ConvPins[openID] {
		if s.data.Conversations[id] != nil {
			out[id] = t
		}
	}
	return out
}

// GetDriveCacheFolder / SetDriveCacheFolder 个人云盘附件缓存文件夹 token
func (s *Store) GetDriveCacheFolder(openID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.DriveCacheFolders[openID]
}

func (s *Store) SetDriveCacheFolder(openID, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data.DriveCacheFolders
	s.data.DriveCacheFolders = maps.Clone(previous)
	if s.data.DriveCacheFolders == nil {
		s.data.DriveCacheFolders = make(map[string]string)
	}
	s.data.DriveCacheFolders[openID] = token
	if err := s.save(); err != nil {
		s.data.DriveCacheFolders = previous
		return err
	}
	return nil
}

// GetFileDriveURL 读取非图片附件转存飞书云盘后的持久化访问链接
func (s *Store) GetFileDriveURL(cacheKey string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.FileDriveCache[cacheKey]
}

// SetFileDriveURL 保存非图片附件转存飞书云盘后的访问链接
func (s *Store) SetFileDriveURL(cacheKey, driveURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data.FileDriveCache
	s.data.FileDriveCache = maps.Clone(previous)
	if s.data.FileDriveCache == nil {
		s.data.FileDriveCache = make(map[string]string)
	}
	s.data.FileDriveCache[cacheKey] = driveURL
	if err := s.save(); err != nil {
		s.data.FileDriveCache = previous
		return err
	}
	return nil
}

// GetWorkspaceLinks 某人在某范围下的关联（拷贝）
func (s *Store) GetWorkspaceLinks(openID, scope string) []model.WorkspaceLink {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]model.WorkspaceLink(nil), s.data.WorkspaceLinks[openID][scope]...)
}

// AddWorkspaceLink 追加关联；同一来源/空间/token 已存在则返回已有的那条（不重复加）
func (s *Store) AddWorkspaceLink(openID, scope string, l model.WorkspaceLink) (model.WorkspaceLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.data.WorkspaceLinks[openID][scope] {
		if e.Source == l.Source && e.Kind == l.Kind && e.Token == l.Token && e.SpaceID == l.SpaceID {
			return e, nil
		}
	}
	l.ID = fmt.Sprintf("wl_%d", time.Now().UnixNano())
	l.AddedAt = time.Now()
	items := append(slices.Clone(s.data.WorkspaceLinks[openID][scope]), l)
	if err := s.saveWorkspaceLinksLocked(openID, scope, items); err != nil {
		return model.WorkspaceLink{}, err
	}
	return l, nil
}

// RemoveWorkspaceLink 取消关联（只删自己的）
func (s *Store) RemoveWorkspaceLink(openID, scope, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.data.WorkspaceLinks[openID][scope]
	for i, e := range list {
		if e.ID == id {
			return s.saveWorkspaceLinksLocked(openID, scope, slices.Delete(slices.Clone(list), i, i+1))
		}
	}
	return nil
}

func (s *Store) saveWorkspaceLinksLocked(openID, scope string, links []model.WorkspaceLink) error {
	previous := s.data.WorkspaceLinks
	s.data.WorkspaceLinks = maps.Clone(previous)
	if s.data.WorkspaceLinks == nil {
		s.data.WorkspaceLinks = make(map[string]map[string][]model.WorkspaceLink)
	}
	scopes := maps.Clone(previous[openID])
	if scopes == nil {
		scopes = make(map[string][]model.WorkspaceLink)
	}
	if len(links) == 0 {
		delete(scopes, scope)
	} else {
		scopes[scope] = links
	}
	s.data.WorkspaceLinks[openID] = scopes
	if err := s.save(); err != nil {
		s.data.WorkspaceLinks = previous
		return err
	}
	return nil
}

// GetConversationSnapshot 读取某会话的发起时条目 JSON 快照（深拷贝，不存在返回 nil）
func (s *Store) GetConversationSnapshot(convID string) *model.ConversationSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.ConversationSnapshots[convID].Clone()
}

// SaveConversationSnapshot 保存某会话的发起时条目 JSON 快照，落盘失败时回滚
func (s *Store) SaveConversationSnapshot(convID string, snap *model.ConversationSnapshot) error {
	if strings.TrimSpace(convID) == "" || snap == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data.ConversationSnapshots
	s.data.ConversationSnapshots = maps.Clone(previous)
	if s.data.ConversationSnapshots == nil {
		s.data.ConversationSnapshots = make(map[string]*model.ConversationSnapshot)
	}
	cp := snap.Clone()
	cp.ConversationID = convID
	s.data.ConversationSnapshots[convID] = cp
	if err := s.save(); err != nil {
		s.data.ConversationSnapshots = previous
		return err
	}
	return nil
}
