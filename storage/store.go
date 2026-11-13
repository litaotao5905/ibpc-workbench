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
	UserAuth      *model.FeishuUserAuth            `json:"user_auth,omitempty"`  // 旧版单槽；仍写入最近一次个人令牌，供兼容读取
	UserAuths     map[string]*model.FeishuUserAuth `json:"user_auths,omitempty"` // 按 open_id 保存的个人 user_access_token
	Users         map[string]*model.WorkbenchUser  `json:"users,omitempty"`      // 工作台登录成员（admin / member）
	Sessions      map[string]*model.Session        `json:"sessions,omitempty"`   // 登录会话，key 为 cookie 中的会话 ID
	BitableFields []model.BitableField             `json:"bitable_fields"`
	Tasks         map[string]*model.Task           `json:"tasks"`
	// TaskNumbers 工作台自维护的开发编号映射：多维表格 record_id → 编号数字（显示为 DEV-%03d）。
	// 只增不删：记录删除后编号也不回收，避免别的记录顶号。
	TaskNumbers    map[string]int                   `json:"task_numbers,omitempty"`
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
	// ListColumns 开发清单列表显示哪些多维表格字段、什么顺序（全员共用一份，管理员维护）。
	// ListColumnsSet=false 表示从未配置过，页面按默认列显示。
	ListColumns    []string `json:"list_columns,omitempty"`
	ListColumnsSet bool     `json:"list_columns_set,omitempty"`
	// ListColumnsEditable 列表中可直接编辑的字段（须同时在 ListColumns 里）；可编辑=修改后同步回写多维表格，二者绑定
	ListColumnsEditable []string `json:"list_columns_editable,omitempty"`
	// ConvTitles 会话自定义标题映射：conversation_id → 标题（≤20 字）；没有记录=沿用默认标题
	ConvTitles map[string]string `json:"conv_titles,omitempty"`
	// ConvPins 每个人自己的置顶：open_id → conversation_id → 置顶时间（Unix 毫秒）
	ConvPins map[string]map[string]int64 `json:"conv_pins,omitempty"`
	// DriveCacheFolders 每个人的云盘附件缓存文件夹 token：open_id → folder token
	DriveCacheFolders map[string]string `json:"drive_cache_folders,omitempty"`
	// WorkspaceLinks 工作区关联：open_id → 范围(conv:<会话ID> / task:<开发项ID>) → 关联列表
	WorkspaceLinks map[string]map[string][]model.WorkspaceLink `json:"workspace_links,omitempty"`
	// ListDefs 可配置清单定义（key=ID）；ListCaches 各清单本地缓存（key=清单 ID）
	ListDefs   map[string]*model.ListDef   `json:"list_defs,omitempty"`
	ListCaches map[string]*model.ListCache `json:"list_caches,omitempty"`
	// AIConfig 通用 AI 能力配置（管理员维护；api_key 只存服务端）
	AIConfig *model.AIConfig `json:"ai_config,omitempty"`
	// DevDoc 旧版全局单条记录：只在加载时读出并作废（见 discardLegacyDevDocLocked），不再写入
	DevDoc *model.DevDocRecord `json:"dev_doc,omitempty"`
}

// Store 本地 JSON 持久化存储。
// 约定：所有读接口返回深拷贝，调用方修改返回值不会影响内部数据；
// 需要修改数据时必须调用写方法（如 UpdateConversationFn），在写锁内完成修改与落盘。
type Store struct {
	filePath    string
	mu          sync.RWMutex
	data        StoreData
	statusField string // 多维表格「状态」列名（FieldMapping.Status），用于本地 Fields 同步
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
			Tasks:          make(map[string]*model.Task),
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
	if len(s.data.Tasks) > 0 {
		return nil
	}
	s.seedInitialData()
	s.migrateBindingsLocked()
	return s.save()
}

// SetStatusFieldName 设置多维表格状态列名（与 config FieldMapping.Status 保持一致）
func (s *Store) SetStatusFieldName(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusField = strings.TrimSpace(name)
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
	if parsed.Tasks == nil {
		parsed.Tasks = make(map[string]*model.Task)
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

func cloneTask(t *model.Task) *model.Task {
	if t == nil {
		return nil
	}
	cp := *t
	cp.Fields = maps.Clone(t.Fields)
	cp.AssigneeUsers = slices.Clone(t.AssigneeUsers)
	return &cp
}

func cloneConversation(c *model.Conversation) *model.Conversation {
	return c.Clone()
}

func cloneMessage(m *model.Message) *model.Message {
	if m == nil {
		return nil
	}
	cp := *m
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

// GetListColumns 返回开发清单列表的显示列（字段名，按显示顺序）；第二个返回值为是否配置过
func (s *Store) GetListColumns() ([]string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.data.ListColumns), s.data.ListColumnsSet
}

// SaveListColumns 保存开发清单列表的显示列
func (s *Store) SaveListColumns(cols []string) error {
	return s.SaveListColumnsConfig(cols, s.GetListColumnsEditable())
}

// GetListColumnsEditable 返回列表中可编辑（并回写多维表格）的字段名
func (s *Store) GetListColumnsEditable() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.data.ListColumnsEditable)
}

// SaveListColumnsConfig 同时保存显示列与其中的可编辑列
func (s *Store) SaveListColumnsConfig(cols, editable []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prior := s.data
	s.data.ListColumns = slices.Clone(cols)
	s.data.ListColumnsSet = true
	s.data.ListColumnsEditable = slices.Clone(editable)
	if err := s.save(); err != nil {
		s.data = prior
		return err
	}
	return nil
}

// SetTaskField 只改本地任务的一个动态字段值（value=nil 表示清空），mutate 可选，在改完字段后修正任务的归一化字段；返回任务副本
func (s *Store) SetTaskField(taskID, field string, value interface{}, mutate func(*model.Task)) (*model.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task, ok := s.data.Tasks[taskID]
	if !ok {
		return nil, fmt.Errorf("任务不存在: %s", taskID)
	}
	updated := cloneTask(task)
	if updated.Fields == nil {
		updated.Fields = make(map[string]interface{})
	}
	if value == nil {
		delete(updated.Fields, field)
	} else {
		updated.Fields[field] = value
	}
	if mutate != nil {
		mutate(updated) // 由原生字段重新推导标题/优先级/日期等归一化字段
	}
	updated.UpdatedAt = time.Now()
	s.data.Tasks[taskID] = updated
	if err := s.save(); err != nil {
		s.data.Tasks[taskID] = task
		return nil, err
	}
	cp := cloneTask(updated)
	cp.ConversationCount = s.countConversationsLocked(updated)
	return cp, nil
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

// GetTasks 获取任务列表（副本），支持筛选负责人和状态；结果按 ID 排序保证稳定
func (s *Store) GetTasks(filterAssignee string, status string) []*model.Task {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var result []*model.Task
	filterAssignee = strings.TrimSpace(strings.ToLower(filterAssignee))
	status = strings.TrimSpace(status)

	for _, t := range s.data.Tasks {
		// 负责人匹配
		if filterAssignee != "" {
			assignee := strings.ToLower(t.Assignee)
			assigneeID := strings.ToLower(t.AssigneeID)
			matched := strings.Contains(assignee, filterAssignee) || strings.Contains(assigneeID, filterAssignee)
			if !matched {
				continue
			}
		}

		// 状态匹配
		if status != "" && status != "all" && string(t.Status) != status {
			continue
		}

		cp := cloneTask(t)
		cp.ConversationCount = s.countConversationsLocked(t)
		result = append(result, cp)
	}

	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

// GetAllTasks 获取所有任务
func (s *Store) GetAllTasks() []*model.Task {
	return s.GetTasks("", "")
}

// convBelongsToTask 会话归属判断：仅看显式绑定（绑定列表任一项的 ID 或编号匹配），不再看标题/消息文本
func convBelongsToTask(c *model.Conversation, taskID, taskCodeUpper string) bool {
	return c.BoundTo(taskID, taskCodeUpper)
}

// migrateBindingsLocked 旧数据（只有 task_id / task_code）迁移为绑定列表；只有编号的旧绑定按编号找回开发项 ID。
// 只改内存，下次写入时一并落盘。调用方须持有写锁。
func (s *Store) migrateBindingsLocked() bool {
	devChanged := false
	for _, c := range s.data.Conversations {
		if c == nil {
			continue
		}
		if len(c.TaskIDs) == 0 && strings.TrimSpace(c.TaskID) == "" && strings.TrimSpace(c.TaskCode) != "" {
			if t := s.taskByCodeLocked(c.TaskCode); t != nil {
				c.TaskID = t.ID
			}
		}
		before := c.DevRecordIDs()
		c.NormalizeBinding()
		c.NormalizeSources()
		if !slices.Equal(before, c.DevRecordIDs()) {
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

func (s *Store) taskByCodeLocked(code string) *model.Task {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil
	}
	for _, t := range s.data.Tasks {
		if strings.EqualFold(strings.TrimSpace(t.Code), code) {
			return t
		}
	}
	return nil
}

func (s *Store) countConversationsLocked(task *model.Task) int {
	if task == nil {
		return 0
	}
	code := strings.ToUpper(strings.TrimSpace(task.Code))
	cnt := 0
	for _, c := range s.data.Conversations {
		if convBelongsToTask(c, task.ID, code) {
			cnt++
		}
	}
	return cnt
}

func (s *Store) GetTaskByID(id string) *model.Task {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if t, ok := s.data.Tasks[id]; ok {
		cp := cloneTask(t)
		cp.ConversationCount = s.countConversationsLocked(t)
		return cp
	}
	return nil
}

func (s *Store) GetTaskByCode(code string) *model.Task {
	if strings.TrimSpace(code) == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range s.data.Tasks {
		if t.Code == code {
			cp := cloneTask(t)
			cp.ConversationCount = s.countConversationsLocked(t)
			return cp
		}
	}
	return nil
}

func (s *Store) UpsertTask(task *model.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	stored := cloneTask(task)
	if existing, ok := s.data.Tasks[stored.ID]; ok {
		stored.CreatedAt = existing.CreatedAt
	} else if stored.CreatedAt.IsZero() {
		stored.CreatedAt = now
	}
	stored.UpdatedAt = now

	previous := s.data.Tasks[stored.ID]
	s.data.Tasks[stored.ID] = stored
	if err := s.save(); err != nil {
		if previous == nil {
			delete(s.data.Tasks, stored.ID)
		} else {
			s.data.Tasks[stored.ID] = previous
		}
		return err
	}
	return nil
}

func (s *Store) ReplaceTasks(tasks []*model.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data
	s.data.TaskNumbers = maps.Clone(s.data.TaskNumbers)
	s.assignTaskNumbersLocked(tasks)

	newMap := make(map[string]*model.Task, len(tasks))
	now := time.Now()

	for i, task := range tasks {
		stored := cloneTask(task)
		if stored == nil {
			continue
		}
		if stored.ID == "" {
			if stored.BitableRecordID != "" {
				stored.ID = fmt.Sprintf("task_bt_%s", stored.BitableRecordID)
			} else {
				stored.ID = fmt.Sprintf("task_%d_%d", now.UnixNano(), i)
			}
		}

		if existing, ok := s.data.Tasks[stored.ID]; ok {
			stored.CreatedAt = existing.CreatedAt
		} else if stored.CreatedAt.IsZero() {
			stored.CreatedAt = now
		}
		stored.UpdatedAt = now
		newMap[stored.ID] = stored
	}

	st := s.migrateTableSwitchLocked(newMap)
	s.data.Tasks = newMap
	if err := s.save(); err != nil {
		s.data = previous
		return err
	}
	if st.Switched {
		log.Printf("🔀 检测到开发清单换表：会话绑定按标题迁移 %d 条，无法对应而转为通用的 %d 条", st.Rebound, st.Unmatched)
	}
	return nil
}

func (s *Store) BatchUpsertTasks(tasks []*model.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previousTasks, previousNumbers := s.data.Tasks, s.data.TaskNumbers
	s.data.Tasks = maps.Clone(previousTasks)
	s.data.TaskNumbers = maps.Clone(previousNumbers)
	s.assignTaskNumbersLocked(tasks)

	// 当成功拉取到飞书真实多维表格数据时，清除初始演示种子任务，保证清单真实纯粹
	if len(tasks) > 0 {
		for id, t := range s.data.Tasks {
			if strings.HasPrefix(id, "task_00") || strings.HasPrefix(t.BitableRecordID, "rec_demo_") {
				delete(s.data.Tasks, id)
			}
		}
	}

	now := time.Now()
	for i, task := range tasks {
		stored := cloneTask(task)
		if stored == nil {
			continue
		}
		var existingID string
		for _, ex := range s.data.Tasks {
			if (stored.BitableRecordID != "" && ex.BitableRecordID == stored.BitableRecordID) ||
				(stored.Code != "" && ex.Code == stored.Code) {
				existingID = ex.ID
				break
			}
		}

		if existingID != "" {
			existing := s.data.Tasks[existingID]
			stored.ID = existingID
			stored.CreatedAt = existing.CreatedAt
		} else {
			if stored.ID == "" {
				stored.ID = fmt.Sprintf("task_%d_%d", now.UnixNano(), i)
			}
			stored.CreatedAt = now
		}
		stored.UpdatedAt = now
		s.data.Tasks[stored.ID] = stored
	}

	if err := s.save(); err != nil {
		s.data.Tasks, s.data.TaskNumbers = previousTasks, previousNumbers
		return err
	}
	return nil
}

// UpdateTaskStatus 更新任务状态（本地 Fields 状态列使用 SetStatusFieldName 设置的列名）
func (s *Store) UpdateTaskStatus(taskID string, status model.TaskStatus) (*model.Task, error) {
	return s.UpdateTaskStatusWithField(taskID, status, "")
}

// UpdateTaskStatusWithField 更新任务状态，并把中文状态写入本地 Fields[statusField]；
// statusField 为空时使用 SetStatusFieldName 设置的列名，再为空时使用「状态」。返回副本。
func (s *Store) UpdateTaskStatusWithField(taskID string, status model.TaskStatus, statusField string) (*model.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	task, ok := s.data.Tasks[taskID]
	if !ok {
		return nil, fmt.Errorf("任务不存在: %s", taskID)
	}

	col := strings.TrimSpace(statusField)
	if col == "" {
		col = s.statusField
	}
	if col == "" {
		col = defaultStatusField
	}

	updated := cloneTask(task)
	updated.Status = status
	updated.UpdatedAt = time.Now()
	if updated.Fields != nil {
		updated.Fields[col] = mapStatusToChinese(status)
	}
	s.data.Tasks[taskID] = updated
	if err := s.save(); err != nil {
		s.data.Tasks[taskID] = task // 落盘失败回滚
		return nil, err
	}
	cp := cloneTask(updated)
	cp.ConversationCount = s.countConversationsLocked(updated)
	return cp, nil
}

// UpdateTaskStatusOption 按多维表格「开发状态」真实选项更新本地任务：Fields[statusField]=option、Status=status；
// progress>=0 时同时更新 Progress。statusField 为空时同 UpdateTaskStatusWithField 的取列规则。返回副本。
func (s *Store) UpdateTaskStatusOption(taskID, statusField, option string, status model.TaskStatus, progress int) (*model.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	task, ok := s.data.Tasks[taskID]
	if !ok {
		return nil, fmt.Errorf("任务不存在: %s", taskID)
	}

	col := strings.TrimSpace(statusField)
	if col == "" {
		col = s.statusField
	}
	if col == "" {
		col = defaultStatusField
	}

	updated := cloneTask(task)
	updated.Status = status
	if progress >= 0 {
		updated.Progress = progress
	}
	updated.UpdatedAt = time.Now()
	if updated.Fields == nil {
		updated.Fields = make(map[string]interface{})
	}
	updated.Fields[col] = option
	s.data.Tasks[taskID] = updated
	if err := s.save(); err != nil {
		s.data.Tasks[taskID] = task // 落盘失败回滚
		return nil, err
	}
	cp := cloneTask(updated)
	cp.ConversationCount = s.countConversationsLocked(updated)
	return cp, nil
}

func mapStatusToChinese(s model.TaskStatus) string {
	switch s {
	case model.StatusPending:
		return "待开发"
	case model.StatusInProgress:
		return "进行中"
	case model.StatusReview:
		return "联调中"
	case model.StatusDone:
		return "已完成"
	case model.StatusBlocked:
		return "已挂起"
	default:
		return string(s)
	}
}

// convViewLocked 生成会话的只读副本（补齐消息数与发起人头像），不修改共享数据。调用方须持有读锁或写锁。
func (s *Store) convViewLocked(c *model.Conversation) *model.Conversation {
	cp := cloneConversation(c)
	cp.CustomTitle = s.data.ConvTitles[c.ID]
	if n := len(s.data.Messages[c.ID]); n > 0 {
		cp.MessageCount = n
	}
	// 编号以当前开发清单为准（开发项编号由工作台映射，通常不变；这里只修正展示）
	for i, id := range cp.TaskIDs {
		if t := s.data.Tasks[id]; t != nil && t.Code != "" && i < len(cp.TaskCodes) {
			cp.TaskCodes[i] = t.Code
		}
	}
	if len(cp.TaskCodes) > 0 {
		cp.TaskCode = cp.TaskCodes[0]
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

// GetConversationsByTask 根据任务 ID 或开发项编号过滤会话（只看显式绑定，返回副本）
func (s *Store) GetConversationsByTask(taskID, taskCode string) []*model.Conversation {
	taskID = strings.TrimSpace(taskID)
	taskCode = strings.ToUpper(strings.TrimSpace(taskCode))

	if strings.ToLower(taskID) == "general" || strings.ToLower(taskID) == "none" || taskCode == "GENERAL" {
		return s.GetGeneralConversations()
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if taskCode == "" && taskID != "" {
		if t, ok := s.data.Tasks[taskID]; ok {
			taskCode = strings.ToUpper(strings.TrimSpace(t.Code))
		}
	}

	result := make([]*model.Conversation, 0)
	if taskCode == "" && taskID == "" {
		return result
	}

	for _, c := range s.data.Conversations {
		if convBelongsToTask(c, taskID, taskCode) {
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

func (s *Store) GetConversationsByTaskID(taskID string) []*model.Conversation {
	return s.GetConversationsByTask(taskID, "")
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

// Task 按开发项 ID 取内部对象（只读）
func (b *ConversationBatch) Task(taskID string) *model.Task {
	return b.s.data.Tasks[taskID]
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
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].CreatedAt.Before(merged[j].CreatedAt)
	})

	old := local
	var oldConv *model.Conversation
	s.data.Messages[convID] = merged
	if c, ok := s.data.Conversations[convID]; ok {
		oldConv = c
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
		updated.HasNew = false
		s.data.Conversations[convID] = updated
	}
	if err := s.save(); err != nil {
		s.restoreMessagesLocked(convID, old, existed, oldConv)
		return cloneMessages(old), err
	}
	return cloneMessages(merged), nil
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
	if strings.Contains(nameOrID, "呆呆鸟") || nameOrID == "bot" {
		return "https://s1-imfile.feishucdn.com/static-resource/v1/v3_0013i_62c3c241-fd87-4e38-be56-05b699bf1b2g~?image_size=100x100&cut_type=&quality=&format=jpeg&sticker_format=.webp"
	}

	// 2. 从当前已授权用户信息中匹配
	if s.data.UserAuth != nil && s.data.UserAuth.AvatarURL != "" {
		if s.data.UserAuth.Name == nameOrID || s.data.UserAuth.OpenID == nameOrID {
			return s.data.UserAuth.AvatarURL
		}
	}

	// 3. 从项目成员缓存中匹配 (优先全字匹配 Name 或 OpenID)
	if s.data.ProjectMembers != nil {
		if m, ok := s.data.ProjectMembers[nameOrID]; ok && m.AvatarURL != "" {
			return m.AvatarURL
		}
		for k, m := range s.data.ProjectMembers {
			if m.OpenID == nameOrID || m.Name == nameOrID || strings.EqualFold(k, nameOrID) || strings.Contains(nameOrID, k) || strings.Contains(k, nameOrID) {
				if m.AvatarURL != "" {
					return m.AvatarURL
				}
			}
		}
	}

	// 4. 常见开发者兜底
	if nameOrID == "李涛涛" || nameOrID == "我" {
		return "https://s1-imfile.feishucdn.com/static-resource/v1/v3_00i2_90d3d546-c9eb-4555-a610-e0d39a8deb6g~?image_size=72x72&cut_type=default-face&quality=&format=jpeg&sticker_format=.webp"
	}

	return ""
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
			if m.OpenID == nameOrID || m.Name == nameOrID || strings.EqualFold(k, nameOrID) || strings.Contains(nameOrID, k) || strings.Contains(k, nameOrID) {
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

	// 1. 若绑定了开发任务，优先以任务的主责任人(Assignee)为话题归属人
	if c.TaskID != "" || c.TaskCode != "" {
		var task *model.Task
		if c.TaskID != "" {
			task = s.data.Tasks[c.TaskID]
		}
		if task == nil && c.TaskCode != "" {
			for _, t := range s.data.Tasks {
				if strings.EqualFold(strings.TrimSpace(t.Code), strings.TrimSpace(c.TaskCode)) {
					task = t
					break
				}
			}
		}
		if task != nil && task.Assignee != "" {
			primary := strings.TrimSpace(strings.Split(strings.Split(task.Assignee, ",")[0], "，")[0])
			if primary != "" {
				c.CreatorName = primary
				c.CreatorAvatar = s.getUserAvatarLocked(primary)
				return
			}
		}
	}

	// 2. 如果自身没有 CreatorName，从会话第一条用户消息反推
	if c.CreatorName == "" {
		if msgs, ok := s.data.Messages[c.ID]; ok && len(msgs) > 0 {
			for _, m := range msgs {
				if m.SenderType == "user" && m.SenderName != "" {
					c.CreatorName = m.SenderName
					if m.SenderAvatar != "" {
						c.CreatorAvatar = m.SenderAvatar
					} else {
						c.CreatorAvatar = s.getUserAvatarLocked(m.SenderName)
					}
					return
				}
			}
		}
	}

	// 3. 如果已有 CreatorName 但无 CreatorAvatar，从头像字典反查
	if c.CreatorName != "" && c.CreatorAvatar == "" {
		c.CreatorAvatar = s.getUserAvatarLocked(c.CreatorName)
	}

	// 4. 如果仍为空，兜底使用已授权用户或默认开发者
	if c.CreatorName == "" {
		if s.data.UserAuth != nil && s.data.UserAuth.Name != "" {
			c.CreatorName = s.data.UserAuth.Name
			c.CreatorAvatar = s.data.UserAuth.AvatarURL
		} else {
			c.CreatorName = "李涛涛"
			c.CreatorAvatar = s.getUserAvatarLocked("李涛涛")
		}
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
