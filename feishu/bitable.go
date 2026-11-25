package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
)

const (
	// maxBitablePages 多维表格列表接口翻页上限（防止 page_token 异常导致死循环）
	maxBitablePages = 100
	// fieldSelectSingle / fieldSelectMulti 多维表格单选 / 多选字段类型
	fieldNumber       = 2
	fieldSelectSingle = 3
	fieldSelectMulti  = 4
)

// cstZone 多维表格日期统一按东八区换算
var cstZone = time.FixedZone("CST", 8*3600)

type BitableService struct {
	client *Client
	cfg    *config.AppConfig

	fieldMu       sync.RWMutex
	cachedFields  []model.BitableField
	lastFieldSync time.Time

	memberMu      sync.RWMutex
	cachedMembers map[string]model.UserProfileInfo
	// memberByRecord 通讯录 record_id → 人员（用于解析关联字段只返回 record_ids 的情况）
	memberByRecord map[string]model.UserProfileInfo

	// tableMu 保护 appToken+表名 → table_id 的解析缓存
	tableMu    sync.Mutex
	tableCache map[string]string
}

func NewBitableService(client *Client, cfg *config.AppConfig) *BitableService {
	return &BitableService{
		client:         client,
		cfg:            cfg,
		cachedMembers:  make(map[string]model.UserProfileInfo),
		memberByRecord: make(map[string]model.UserProfileInfo),
		tableCache:     make(map[string]string),
	}
}

// bitableFieldItem 字段定义（含单选/多选选项）
type bitableFieldItem struct {
	FieldID   string `json:"field_id"`
	FieldName string `json:"field_name"`
	Type      int    `json:"type"`
	UIType    string `json:"ui_type"`
	IsPrimary bool   `json:"is_primary"`
	Property  *struct {
		Multiple *bool `json:"multiple"`
		Options  []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"options"`
	} `json:"property"`
}

func (f bitableFieldItem) optionNames() []string {
	if f.Property == nil {
		return nil
	}
	names := make([]string, 0, len(f.Property.Options))
	for _, o := range f.Property.Options {
		if o.Name != "" {
			names = append(names, o.Name)
		}
	}
	return names
}

func (f bitableFieldItem) optionIDs() map[string]string {
	if f.Property == nil || len(f.Property.Options) == 0 {
		return nil
	}
	ids := make(map[string]string, len(f.Property.Options))
	for _, o := range f.Property.Options {
		if o.Name != "" && o.ID != "" {
			ids[o.Name] = o.ID
		}
	}
	return ids
}

type bitableRecordItem struct {
	RecordID         string                 `json:"record_id"`
	LastModifiedTime int64                  `json:"last_modified_time"`
	Fields           map[string]interface{} `json:"fields"`
}

// bitablePageEnvelope 多维表格列表接口通用分页响应
type bitablePageEnvelope struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		HasMore   bool            `json:"has_more"`
		PageToken string          `json:"page_token"`
		Total     *int            `json:"total,omitempty"`
		Items     json.RawMessage `json:"items"`
	} `json:"data"`
}

// requestErr 包装请求错误：网络错误（netError）与飞书接口错误（apiError / ErrUserAuthExpired）保留原始类型，信息中不含「网络异常」误导
func requestErr(what string, err error) error {
	return fmt.Errorf("请求%s失败: %w", what, err)
}

// fetchAllPages 按 has_more/page_token 循环翻页 GET basePath，每页 items 交给 onItems 解析
func isBitableTransientPageError(err error, code int, msg string) bool {
	if code == 1254607 || strings.Contains(msg, "Data not ready") {
		return true
	}
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "context deadline exceeded") || strings.Contains(low, "1254607") || strings.Contains(low, "data not ready")
}

func (b *BitableService) fetchAllPages(basePath string, q url.Values, what string, onItems func(items json.RawMessage) error) error {
	return b.fetchPagesLoop(basePath, q, what, func(items json.RawMessage, _ bool) error {
		if len(items) == 0 {
			return nil
		}
		return onItems(items)
	})
}

var bitableRetryBackoff = func(attempt int) time.Duration {
	switch attempt {
	case 1:
		return 3 * time.Second
	case 2:
		return 6 * time.Second
	default:
		return 12 * time.Second
	}
}

func (b *BitableService) fetchPageWithRetry(method, fullPath string, body any, what string) (bitablePageEnvelope, error) {
	var env bitablePageEnvelope
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(bitableRetryBackoff(attempt))
		}
		respBytes, err := b.client.DoRequest(method, fullPath, body)
		if err != nil {
			lastErr = requestErr(what, err)
			if isBitableTransientPageError(err, 0, "") && attempt < 2 {
				continue
			}
			return env, lastErr
		}
		if err := json.Unmarshal(respBytes, &env); err != nil {
			return env, fmt.Errorf("解析%s响应失败: %w", what, err)
		}
		if env.Code != 0 {
			lastErr = fmt.Errorf("%s接口返回错误 [code=%d]: %s", what, env.Code, env.Msg)
			if isBitableTransientPageError(nil, env.Code, env.Msg) && attempt < 2 {
				continue
			}
			return env, lastErr
		}
		return env, nil
	}
	return env, lastErr
}

func (b *BitableService) fetchPagesLoop(basePath string, q url.Values, what string, onPage func(items json.RawMessage, hasMore bool) error) error {
	if q == nil {
		q = url.Values{}
	}
	pageToken := ""
	for page := 0; page < maxBitablePages; page++ {
		if pageToken != "" {
			q.Set("page_token", pageToken)
		} else {
			q.Del("page_token")
		}
		env, err := b.fetchPageWithRetry("GET", basePath+"?"+q.Encode(), nil, what)
		if err != nil {
			return err
		}
		hasMore := env.Data.HasMore && env.Data.PageToken != ""
		raw := env.Data.Items
		if string(raw) == "null" {
			raw = nil
		}
		if err := onPage(raw, hasMore); err != nil {
			return fmt.Errorf("解析%s数据失败: %w", what, err)
		}
		if !hasMore {
			return nil
		}
		pageToken = env.Data.PageToken
	}
	return fmt.Errorf("%s翻页超过 %d 页上限，已中止", what, maxBitablePages)
}

// FetchTableRevision 查询数据表当前 revision；用于同步前快速判断表结构或记录是否发生过变更。
func (b *BitableService) FetchTableRevision(appToken, tableID string) (int64, error) {
	tables, err := b.listTables(appToken)
	if err != nil {
		return 0, err
	}
	for _, t := range tables {
		if t.TableID == tableID {
			return t.Revision, nil
		}
	}
	return 0, nil
}

// listTables 翻页拉取多维表格下全部可见数据表
func (b *BitableService) listTables(appToken string) ([]model.BitableTableInfo, error) {
	var tables []model.BitableTableInfo
	q := url.Values{}
	q.Set("page_size", "100")
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables", url.PathEscape(appToken))
	err := b.fetchAllPages(path, q, "多维表格数据表列表", func(items json.RawMessage) error {
		var page []model.BitableTableInfo
		if err := json.Unmarshal(items, &page); err != nil {
			return err
		}
		tables = append(tables, page...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tables, nil
}

// listRecords 翻页拉取数据表全部记录
func (b *BitableService) listRecords(appToken, tableID, viewID, what string) ([]bitableRecordItem, error) {
	var records []bitableRecordItem
	q := url.Values{}
	q.Set("page_size", "500")
	q.Set("automatic_fields", "true")
	if viewID != "" {
		q.Set("view_id", viewID)
	}
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records", url.PathEscape(appToken), url.PathEscape(tableID))
	err := b.fetchAllPages(path, q, what, func(items json.RawMessage) error {
		var page []bitableRecordItem
		if err := json.Unmarshal(items, &page); err != nil {
			return err
		}
		records = append(records, page...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return records, nil
}

// listFieldDefs 翻页拉取数据表全部字段定义（含选项）
func (b *BitableService) listFieldDefs(appToken, tableID string) ([]bitableFieldItem, error) {
	var defs []bitableFieldItem
	q := url.Values{}
	q.Set("page_size", "100")
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/fields", url.PathEscape(appToken), url.PathEscape(tableID))
	err := b.fetchAllPages(path, q, "多维表格字段定义", func(items json.RawMessage) error {
		var page []bitableFieldItem
		if err := json.Unmarshal(items, &page); err != nil {
			return err
		}
		defs = append(defs, page...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return defs, nil
}

// ExtractTableIDFromInput 从用户输入中提取 table_id 或表名 (支持直接传 tbl_xxx、表名、或包含 ?table=tbl_xxx 的完整飞书链接)
func ExtractTableIDFromInput(input string) string {
	input = strings.TrimSpace(input)
	if strings.Contains(input, "table=") {
		u, err := url.Parse(input)
		if err == nil {
			if tbl := u.Query().Get("table"); tbl != "" {
				return tbl
			}
		}
	}
	return input
}

// identityLabel 当前请求身份的可读描述
func (b *BitableService) identityLabel() string {
	id := b.client.currentIdentity()
	if name, ok := strings.CutPrefix(id, "user:"); ok {
		return "用户 " + name
	}
	return "应用身份"
}

// resolveTableID 解析目标数据表 ID（若配置的是表名如“开发清单”，通过飞书 OpenAPI 精确匹配查询其真实 table_id，结果按 appToken+表名缓存）
func (b *BitableService) resolveTableID(appToken, tableIDOrName string) (string, error) {
	tableIDOrName = ExtractTableIDFromInput(tableIDOrName)
	if strings.HasPrefix(tableIDOrName, "tbl") {
		return tableIDOrName, nil
	}
	if tableIDOrName == "" {
		tableIDOrName = "开发清单"
	}

	cacheKey := appToken + "\x00" + tableIDOrName
	b.tableMu.Lock()
	if id, ok := b.tableCache[cacheKey]; ok {
		b.tableMu.Unlock()
		return id, nil
	}
	b.tableMu.Unlock()

	tables, err := b.listTables(appToken)
	if err != nil {
		return "", err
	}

	var available []string
	for _, item := range tables {
		available = append(available, fmt.Sprintf("「%s」", item.Name))
		if item.Name == tableIDOrName {
			b.tableMu.Lock()
			if b.tableCache == nil {
				b.tableCache = make(map[string]string)
			}
			b.tableCache[cacheKey] = item.TableID
			b.tableMu.Unlock()
			return item.TableID, nil
		}
	}

	visible := "无"
	if len(available) > 0 {
		visible = strings.Join(available, "、")
	}
	return "", fmt.Errorf("未在多维表格中找到名为「%s」的数据表（本次使用身份：%s；该身份可见的数据表：%s）。建议：在多维表格高级权限中给应用所在角色开通该表，或完成个人授权；也可在配置中直接填写 table_id（tbl 开头）",
		tableIDOrName, b.identityLabel(), visible)
}

// GetTables 获取当前多维表格应用下所有可见的数据表列表
func (b *BitableService) GetTables(appToken string) ([]model.BitableTableInfo, error) {
	if appToken == "" {
		appToken = b.cfg.Snapshot().Bitable.AppToken
	}
	return b.listTables(appToken)
}

// FetchTableFields 获取飞书多维表格的所有字段定义（支持缓存与定期/强制刷新；网络请求不持有锁）
func (b *BitableService) FetchTableFields(forceRefresh bool) ([]model.BitableField, error) {
	snapshot := b.cfg.Snapshot()
	b.fieldMu.RLock()
	if !forceRefresh && len(b.cachedFields) > 0 && time.Since(b.lastFieldSync) < 10*time.Minute {
		fields := b.cachedFields
		b.fieldMu.RUnlock()
		return fields, nil
	}
	b.fieldMu.RUnlock()

	appToken := snapshot.Bitable.AppToken
	tableID := snapshot.Bitable.TableID

	var fields []model.BitableField
	// 若处于 Mock 或未填写表格 Token，返回标准预设字段
	if snapshot.Server.Mock || appToken == "" || tableID == "" || strings.HasPrefix(appToken, "bascnAbCd") {
		fields = getDefaultSchemaFields(b.cfg)
	} else {
		realTableID, err := b.resolveTableID(appToken, tableID)
		if err != nil {
			return nil, err
		}
		defs, err := b.listFieldDefs(appToken, realTableID)
		if err != nil {
			return nil, fmt.Errorf("获取多维表格字段定义失败: %w", err)
		}
		for _, item := range defs {
			var mult *bool
			if item.Property != nil && item.Property.Multiple != nil {
				m := *item.Property.Multiple
				mult = &m
			}
			fields = append(fields, model.BitableField{
				FieldID:   item.FieldID,
				FieldName: item.FieldName,
				Type:      item.Type,
				UIType:    item.UIType,
				IsPrimary: item.IsPrimary,
				Multiple:  mult,
				Options:   item.optionNames(),
				OptionIDs: item.optionIDs(),
			})
		}
	}

	b.fieldMu.Lock()
	b.cachedFields = fields
	b.lastFieldSync = time.Now()
	b.fieldMu.Unlock()
	return fields, nil
}

func (b *BitableService) InvalidateFields() {
	b.fieldMu.Lock()
	defer b.fieldMu.Unlock()
	b.cachedFields = nil
	b.lastFieldSync = time.Time{}
}

// CachedFields 返回内存里的字段定义副本（含单选选项）。没有缓存时返回 nil，不访问飞书。
func (b *BitableService) CachedFields() []model.BitableField {
	b.fieldMu.RLock()
	defer b.fieldMu.RUnlock()
	return cloneBitableFields(b.cachedFields)
}

func cloneBitableFields(in []model.BitableField) []model.BitableField {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.BitableField, len(in))
	for i, f := range in {
		out[i] = f
		if f.Multiple != nil {
			m := *f.Multiple
			out[i].Multiple = &m
		}
		out[i].OptionIDs = maps.Clone(f.OptionIDs)
		if len(f.Options) > 0 {
			out[i].Options = append([]string(nil), f.Options...)
		}
	}
	return out
}

// SetCachedMembers 设置或更新项目成员缓存
func (b *BitableService) SetCachedMembers(members map[string]model.UserProfileInfo) {
	b.memberMu.Lock()
	defer b.memberMu.Unlock()
	b.cachedMembers = members
}

// FetchProjectMembers 从多维表格的「通讯录」数据表中拉取全部项目人员的真实飞书头像与信息
func (b *BitableService) FetchProjectMembers() (map[string]model.UserProfileInfo, error) {
	appToken := b.cfg.Snapshot().Bitable.AppToken
	if appToken == "" {
		return nil, fmt.Errorf("多维表格 app_token 未配置")
	}

	// 查找通讯录数据表
	contactsTableID, err := b.resolveTableID(appToken, "通讯录")
	if err != nil {
		contactsTableID, err = b.resolveTableID(appToken, "tblkW28telFFo43o")
		if err != nil {
			return nil, fmt.Errorf("解析通讯录数据表失败: %w", err)
		}
	}

	records, err := b.listRecords(appToken, contactsTableID, "", "通讯录记录")
	if err != nil {
		return nil, fmt.Errorf("拉取通讯录失败: %w", err)
	}

	members := make(map[string]model.UserProfileInfo)
	byRecord := make(map[string]model.UserProfileInfo)

	// 预置呆呆鸟
	botAvatar := "https://s1-imfile.feishucdn.com/static-resource/v1/v3_0013i_62c3c241-fd87-4e38-be56-05b699bf1b2g~?image_size=100x100&cut_type=&quality=&format=jpeg&sticker_format=.webp"
	members["呆呆鸟"] = model.UserProfileInfo{
		Name:      "呆呆鸟",
		AvatarURL: botAvatar,
		Role:      "AI 智能研发助手",
	}

	for _, item := range records {
		var name string
		if n, ok := item.Fields["姓名"].(string); ok {
			name = strings.TrimSpace(n)
		}
		var role string
		if r, ok := item.Fields["角色"].(string); ok {
			role = strings.TrimSpace(r)
		}
		var email string
		if e, ok := item.Fields["邮箱"].(string); ok {
			email = strings.TrimSpace(e)
		}
		var mobile string
		if m, ok := item.Fields["手机"].(string); ok {
			mobile = strings.TrimSpace(m)
		}

		var openID string
		var avatarURL string
		var feishuName string

		// 解析飞书用户
		if uVal, ok := item.Fields["飞书用户"]; ok && uVal != nil {
			switch uList := uVal.(type) {
			case []interface{}:
				if len(uList) > 0 {
					if uMap, ok := uList[0].(map[string]interface{}); ok {
						if a, ok := uMap["avatar_url"].(string); ok {
							avatarURL = a
						}
						if id, ok := uMap["id"].(string); ok {
							openID = id
						}
						if fn, ok := uMap["name"].(string); ok {
							feishuName = strings.TrimSpace(fn)
						}
					}
				}
			case map[string]interface{}:
				if a, ok := uList["avatar_url"].(string); ok {
					avatarURL = a
				}
				if id, ok := uList["id"].(string); ok {
					openID = id
				}
				if fn, ok := uList["name"].(string); ok {
					feishuName = strings.TrimSpace(fn)
				}
			}
		}

		if name == "" && feishuName != "" {
			name = feishuName
		}
		if name == "" {
			continue
		}

		info := model.UserProfileInfo{
			Name:      name,
			OpenID:    openID,
			AvatarURL: avatarURL,
			Role:      role,
			Email:     email,
			Mobile:    mobile,
		}

		members[name] = info
		if item.RecordID != "" {
			byRecord[item.RecordID] = info
		}
		if feishuName != "" && feishuName != name {
			members[feishuName] = info
		}
		if openID != "" {
			members[openID] = info
		}
		if en, ok := item.Fields["英文名/别名"].(string); ok && strings.TrimSpace(en) != "" {
			members[strings.TrimSpace(en)] = info
		}
	}

	b.memberMu.Lock()
	b.cachedMembers = members
	b.memberByRecord = byRecord
	b.memberMu.Unlock()

	return members, nil
}

// FetchTasks 从飞书多维表格获取开发任务列表（动态保留全部原始多维表格列）
func (b *BitableService) FetchTasks(filterOnlyMine bool) ([]*model.Task, error) {
	snapshot := b.cfg.Snapshot()
	return b.FetchTasksFrom(snapshot.Bitable.AppToken, snapshot.Bitable.TableID, snapshot.Bitable.ViewID, filterOnlyMine)
}

func (b *BitableService) FetchTasksFrom(appToken, tableID, viewID string, filterOnlyMine bool) ([]*model.Task, error) {
	snapshot := b.cfg.Snapshot()
	if appToken == "" || tableID == "" {
		return nil, fmt.Errorf("多维表格 app_token 或 table_id 未配置")
	}

	realTableID, err := b.resolveTableID(appToken, tableID)
	if err != nil {
		return nil, err
	}
	records, err := b.listRecords(appToken, realTableID, viewID, "多维表格记录")
	if err != nil {
		return nil, err
	}

	mapping := snapshot.Bitable.FieldMapping
	currentUser := strings.TrimSpace(snapshot.Bitable.CurrentUser)
	currentUserID := strings.TrimSpace(snapshot.Feishu.MyUserID)

	b.memberMu.RLock()
	hasMembers := len(b.cachedMembers) > 0
	hasRecordIndex := len(b.memberByRecord) > 0
	b.memberMu.RUnlock()
	// 成员缓存为空，或有关联字段只返回 record_ids 而尚无通讯录 record_id 索引时，拉取通讯录
	if !hasMembers || (!hasRecordIndex && recordsHaveBareLinks(records, b.assigneeColumns(mapping))) {
		_, _ = b.FetchProjectMembers()
	}

	var tasks []*model.Task
	for i, item := range records {
		task := b.mapRecordToTask(item, mapping)
		if mapping.Code == "" {
			task.SeqNo = i + 1 // 动态序号：记录在多维表格里的位置（在「只看我的」过滤之前定，号码不受过滤影响）
		}

		// 如果要求只看“和我相关”，进行匹配
		if filterOnlyMine && currentUser != "" {
			assignee := strings.ToLower(task.Assignee)
			assigneeID := strings.ToLower(task.AssigneeID)
			target := strings.ToLower(currentUser)
			targetID := strings.ToLower(currentUserID)

			matched := strings.Contains(assignee, target) || (targetID != "" && strings.Contains(assigneeID, targetID))

			if !matched {
				continue
			}
		}

		tasks = append(tasks, task)
	}

	return tasks, nil
}

// statusFieldCandidates 状态列候选（与 mapRecordToTask 读取顺序一致）
func statusFieldCandidates(m config.FieldMapping) []string {
	var cands []string
	if m.Status != "" {
		cands = append(cands, m.Status)
	}
	for _, k := range []string{"开发状态", "状态", "流程状态", "进度状态"} {
		if k != m.Status {
			cands = append(cands, k)
		}
	}
	return cands
}

// A legacy enum may write a canonical option or the only matching configured option.
func matchStatusOption(status model.TaskStatus, options []string) string {
	want := mapStatusToChinese(status)
	for _, opt := range options {
		if opt == want {
			return opt
		}
	}
	match := ""
	for _, opt := range options {
		label := strings.TrimSpace(strings.ToLower(opt))
		if label == "" || strings.Contains(label, "不涉及") {
			continue
		}
		if status == model.StatusInProgress && !containsAny(label, "开发中", "进行", "处理中", "progress", "doing") && !isPercentOnly(label) {
			continue
		}
		if parseStatusFromChinese(opt) == status {
			if match != "" {
				return ""
			}
			match = opt
		}
	}
	return match
}

// UpdateRecordStatus 将工作台中的状态更新同步回写到飞书多维表格（单选列只写入已存在的选项，不新增选项）
func (b *BitableService) UpdateRecordStatus(recordID string, status model.TaskStatus) error {
	snapshot := b.cfg.Snapshot()
	appToken := snapshot.Bitable.AppToken
	tableID := snapshot.Bitable.TableID
	if appToken == "" || tableID == "" || recordID == "" {
		return fmt.Errorf("无法回写多维表格：缺少 app_token、table_id 或 record_id")
	}

	realTableID, err := b.resolveTableID(appToken, tableID)
	if err != nil {
		return fmt.Errorf("解析数据表失败: %w", err)
	}

	defs, err := b.listFieldDefs(appToken, realTableID)
	if err != nil {
		return fmt.Errorf("读取状态列定义失败: %w", err)
	}
	byName := make(map[string]bitableFieldItem, len(defs))
	for _, d := range defs {
		byName[d.FieldName] = d
	}
	var statusField *bitableFieldItem
	cands := statusFieldCandidates(snapshot.Bitable.FieldMapping)
	for _, name := range cands {
		if d, ok := byName[name]; ok {
			statusField = &d
			break
		}
	}
	if statusField == nil {
		return fmt.Errorf("多维表格中未找到状态列（已尝试：%s）", strings.Join(cands, "、"))
	}

	var value interface{} = mapStatusToChinese(status)
	if statusField.Type == fieldSelectSingle || statusField.Type == fieldSelectMulti {
		options := statusField.optionNames()
		opt := matchStatusOption(status, options)
		if opt == "" {
			return fmt.Errorf("多维表格状态列无对应选项：%s（状态列「%s」现有选项：%s）", mapStatusToChinese(status), statusField.FieldName, strings.Join(options, "、"))
		}
		if statusField.Type == fieldSelectMulti {
			value = []string{opt}
		} else {
			value = opt
		}
	}

	return b.putRecordFields(appToken, realTableID, recordID, map[string]any{statusField.FieldName: value})
}

// findFieldDef 在配置的开发清单数据表中查找指定字段定义，返回字段、appToken 与真实 table_id
func (b *BitableService) findFieldDef(fieldName string) (*bitableFieldItem, string, string, error) {
	snapshot := b.cfg.Snapshot()
	appToken := snapshot.Bitable.AppToken
	tableID := snapshot.Bitable.TableID
	if appToken == "" || tableID == "" {
		return nil, "", "", fmt.Errorf("多维表格 app_token 或 table_id 未配置")
	}
	fieldName = strings.TrimSpace(fieldName)
	if fieldName == "" {
		return nil, "", "", fmt.Errorf("字段名不能为空")
	}
	realTableID, err := b.resolveTableID(appToken, tableID)
	if err != nil {
		return nil, "", "", fmt.Errorf("解析数据表失败: %w", err)
	}
	defs, err := b.listFieldDefs(appToken, realTableID)
	if err != nil {
		return nil, "", "", fmt.Errorf("读取多维表格字段定义失败: %w", err)
	}
	for i := range defs {
		if defs[i].FieldName == fieldName {
			d := defs[i]
			return &d, appToken, realTableID, nil
		}
	}
	return nil, "", "", fmt.Errorf("多维表格中未找到字段【%s】", fieldName)
}

// GetFieldOptions 返回单选/多选字段的选项名（按飞书原顺序）；字段不是单选/多选时返回错误
func (b *BitableService) GetFieldOptions(fieldName string) ([]string, error) {
	field, _, _, err := b.findFieldDef(fieldName)
	if err != nil {
		return nil, err
	}
	if field.Type != fieldSelectSingle && field.Type != fieldSelectMulti {
		return nil, fmt.Errorf("多维表格字段【%s】不是单选/多选字段", field.FieldName)
	}
	opts := field.optionNames()
	if opts == nil {
		opts = []string{}
	}
	return opts, nil
}

var ErrInvalidSelectOption = errors.New("多维表格选项无效")

// UpdateRecordSelect accepts a configured option ID or its exact name and returns the canonical name.
func (b *BitableService) UpdateRecordSelect(recordID, fieldName, option string) (string, error) {
	if strings.TrimSpace(recordID) == "" {
		return "", fmt.Errorf("无法回写多维表格：缺少 record_id")
	}
	field, appToken, realTableID, err := b.findFieldDef(fieldName)
	if err != nil {
		return "", err
	}
	if field.Type != fieldSelectSingle && field.Type != fieldSelectMulti {
		return "", fmt.Errorf("多维表格字段【%s】不是单选/多选字段", field.FieldName)
	}
	name := ""
	if field.Property != nil && option != "" {
		for _, candidate := range field.Property.Options {
			if candidate.ID == option {
				name = candidate.Name
				break
			}
			if candidate.Name == option {
				name = candidate.Name
			}
		}
	}
	if name == "" {
		return "", fmt.Errorf("多维表格【%s】无此选项：%s: %w", field.FieldName, option, ErrInvalidSelectOption)
	}

	// Feishu's record API expects the option's name even when the caller selected its ID.
	var value any = name
	if field.Type == fieldSelectMulti {
		value = []string{name}
	}
	if err := b.putRecordFields(appToken, realTableID, recordID, map[string]any{field.FieldName: value}); err != nil {
		return "", err
	}
	return name, nil
}

// RefreshNormalized 本地改了原生字段后，按原生字段重新推导任务的标题、说明、优先级、日期、模块（与同步时同一套规则），
// 其余属性（编号、负责人、状态、排序等）保持不变。
func (b *BitableService) RefreshNormalized(t *model.Task, m config.FieldMapping) {
	fresh := b.mapRecordToTask(bitableRecordItem{RecordID: t.BitableRecordID, Fields: t.Fields}, m)
	t.Title = fresh.Title
	t.Description = fresh.Description
	t.Priority = fresh.Priority
	t.StartDate = fresh.StartDate
	t.Deadline = fresh.Deadline
	t.Module = fresh.Module
}

// UpdateRecordValue 把已转换好类型的值写到记录的某个字段（文本 string、数字 float64、日期毫秒时间戳 int64、
// 单选选项名 string；nil=清空）。类型转换与选项校验由调用方完成。
func (b *BitableService) UpdateRecordValue(recordID, fieldName string, value interface{}) error {
	snapshot := b.cfg.Snapshot()
	if strings.TrimSpace(recordID) == "" {
		return fmt.Errorf("无法回写多维表格：缺少 record_id")
	}
	appToken := snapshot.Bitable.AppToken
	tableID := snapshot.Bitable.TableID
	if appToken == "" || tableID == "" {
		return fmt.Errorf("多维表格 app_token 或 table_id 未配置")
	}
	realTableID, err := b.resolveTableID(appToken, tableID)
	if err != nil {
		return fmt.Errorf("解析数据表失败: %w", err)
	}
	return b.putRecordFields(appToken, realTableID, recordID, map[string]interface{}{fieldName: value})
}

// UpdateRecordFieldsIn 把多个字段一次写到指定多维表格的记录（app_token / table_id 由调用方给出）。
// 可配置清单每张对应一张多维表格，不能只认配置里「开发清单」那张表，故单独提供带表标识的版本。
func (b *BitableService) UpdateRecordFieldsIn(appToken, tableID, recordID string, fields map[string]interface{}) error {
	if strings.TrimSpace(recordID) == "" {
		return fmt.Errorf("无法回写多维表格：缺少 record_id")
	}
	if strings.TrimSpace(appToken) == "" || strings.TrimSpace(tableID) == "" {
		return fmt.Errorf("多维表格 app_token 或 table_id 未配置")
	}
	if len(fields) == 0 {
		return fmt.Errorf("没有要写入的字段")
	}
	realTableID, err := b.resolveTableID(appToken, tableID)
	if err != nil {
		return fmt.Errorf("解析数据表失败: %w", err)
	}
	return b.putRecordFields(appToken, realTableID, recordID, fields)
}

// FetchRecordFieldsIn 读取指定记录的当前字段值。
func (b *BitableService) FetchRecordFieldsIn(appToken, tableID, recordID string) (map[string]interface{}, error) {
	realTableID, err := b.resolveTableID(appToken, tableID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records/%s", url.PathEscape(appToken), url.PathEscape(realTableID), url.PathEscape(recordID))
	raw, err := b.client.DoRequest("GET", path, nil)
	if err != nil {
		return nil, requestErr("多维表格记录", err)
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Record bitableRecordItem `json:"record"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("解析多维表格记录失败: %w", err)
	}
	if resp.Code != 0 || resp.Data.Record.RecordID == "" {
		return nil, fmt.Errorf("读取多维表格记录失败 [code=%d]: %s", resp.Code, resp.Msg)
	}
	return resp.Data.Record.Fields, nil
}

// putRecordFields 更新一条记录的指定字段
func (b *BitableService) putRecordFields(appToken, tableID, recordID string, fields map[string]interface{}) error {
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records/%s", url.PathEscape(appToken), url.PathEscape(tableID), url.PathEscape(recordID))
	respBytes, err := b.client.DoRequest("PUT", path, map[string]interface{}{"fields": fields})
	if err != nil {
		return fmt.Errorf("回写多维表格失败: %w", err)
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return fmt.Errorf("解析多维表格回写响应失败: %w", err)
	}
	if resp.Code != 0 {
		return fmt.Errorf("多维表格回写错误 [code=%d]: %s", resp.Code, resp.Msg)
	}
	return nil
}

func (b *BitableService) mapRecordToTask(item bitableRecordItem, m config.FieldMapping) *model.Task {
	now := time.Now()
	task := &model.Task{
		ID:              fmt.Sprintf("task_bt_%s", item.RecordID),
		BitableRecordID: item.RecordID,
		Fields:          item.Fields, // 完整保留多维表格全部动态列
		LastSyncedAt:    now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	// 1. 开发编号 (Code): 优先自定义映射 -> 序号 -> WBS编号 -> 开发编号 -> 任务编号 -> 编号 -> ID
	// 未配置编号字段 = 动态序号：Code 只作内部稳定标识（取 record_id 尾部），界面显示的 #序号 由 FetchTasks 按记录位置补进 SeqNo。
	code := ""
	if m.Code != "" {
		code = extractString(item.Fields[m.Code])
		if code == "" {
			for _, k := range []string{"序号", "WBS编号", "开发编号", "任务编号", "编号", "编码", "ID"} {
				if v := extractString(item.Fields[k]); v != "" {
					code = v
					break
				}
			}
		}
	} else {
		task.CodeHidden = true
	}
	if code != "" {
		// 纯数字序号（如 3）自动格式化为标准工程编号 DEV-003
		if n, err := strconv.Atoi(code); err == nil {
			code = fmt.Sprintf("DEV-%03d", n)
		}
	} else {
		rid := item.RecordID
		if len(rid) > 6 {
			rid = rid[len(rid)-6:]
		}
		code = fmt.Sprintf("DEV-%s", rid)
	}
	task.Code = code

	// 2. 任务标题 (Title): 优先自定义映射 -> 开发项描述 -> 任务 -> 任务名称 -> 任务描述 -> 标题 -> 需求名称 -> 功能菜单
	title := firstText(item.Fields, config.SplitCols(m.Title))
	if title == "" {
		for _, k := range []string{"开发项描述", "任务", "任务名称", "任务描述", "标题", "需求名称", "开发项", "功能菜单"} {
			if v := extractString(item.Fields[k]); v != "" {
				title = v
				break
			}
		}
	}
	if title == "" {
		title = "未命名开发项 (" + task.Code + ")"
	}
	task.Title = title

	// 3. 需求描述 (Description): 优先自定义映射 -> 备注 -> 任务描述 -> 需求描述 -> 详细说明
	desc := firstText(item.Fields, config.SplitCols(m.Description))
	if desc == "" {
		for _, k := range []string{"备注", "任务描述", "需求描述", "需求说明", "详细说明"} {
			if v := extractString(item.Fields[k]); v != "" {
				desc = v
				break
			}
		}
	}
	task.Description = desc

	// 4. 状态 (Status): 优先自定义映射 -> 开发状态 -> 状态 -> 流程状态 -> 进度状态
	rawStatus := firstText(item.Fields, config.SplitCols(m.Status))
	if rawStatus == "" {
		for _, k := range []string{"开发状态", "状态", "流程状态", "进度状态"} {
			if v := extractString(item.Fields[k]); v != "" {
				rawStatus = v
				break
			}
		}
	}
	task.Status = parseStatusFromChinese(rawStatus)

	// 5. 优先级 (Priority)
	// 仅接受可解析为 P0~P3 的值，否则留空（MVP 为模块列，不作为优先级候选）
	priority := normalizePriority(extractString(item.Fields[m.Priority]))
	if priority == "" {
		for _, k := range []string{"优先级", "Priority", "重要程度"} {
			if v := normalizePriority(extractString(item.Fields[k])); v != "" {
				priority = v
				break
			}
		}
	}
	task.Priority = priority

	// 6. 负责人 (Assignee): 自动多源合并 (开发人员、HAND负责人、Yum负责人、FS顾问、测试顾问、参与人、负责人等)
	// 「开发人员」等可能是关联「通讯录」的关联字段：优先取 text/text_arr，只有 record_ids 时按通讯录 record_id 映射成姓名
	var assignees []string
	var assigneeIDs []string
	addAssignee := func(v interface{}) {
		n, id := b.resolveAssignee(v)
		if n != "" {
			assignees = append(assignees, n)
		}
		if id != "" {
			assigneeIDs = append(assigneeIDs, id)
		}
	}

	for _, col := range b.assigneeColumns(m) {
		if item.Fields[col] != nil {
			addAssignee(item.Fields[col])
		}
	}

	if len(assignees) == 0 && m.Assignee == "" && item.Fields["创建人"] != nil {
		addAssignee(item.Fields["创建人"])
	}

	task.Assignee = cleanAndJoinNames(assignees)
	task.AssigneeID = strings.Join(assigneeIDs, ", ")

	// 填充责任人详情与真实飞书头像
	if task.Assignee != "" {
		b.memberMu.RLock()
		members := b.cachedMembers
		b.memberMu.RUnlock()

		parts := strings.Split(task.Assignee, ",")
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			au := model.AssigneeUser{Name: p}
			if mem, ok := members[p]; ok && mem.AvatarURL != "" {
				au.AvatarURL = mem.AvatarURL
				au.OpenID = mem.OpenID
			}
			task.AssigneeUsers = append(task.AssigneeUsers, au)
		}
	}

	// 7. 开始日期 (StartDate): 开发开始时间 -> 开始时间 -> 开始日期 -> FS开始时间 -> 计划开始时间
	startDate := extractDate(item.Fields["开发开始时间"])
	if startDate == "" {
		for _, k := range []string{"开始时间", "开始日期", "FS开始时间", "计划开始时间"} {
			if v := extractDate(item.Fields[k]); v != "" {
				startDate = v
				break
			}
		}
	}
	task.StartDate = startDate

	// 8. 截止/结束日期 (Deadline): 优先自定义映射 -> 开发完成时间 -> 完成时间 -> 截止日期 -> 结束时间
	deadline := ""
	for _, col := range config.SplitCols(m.Deadline) { // 配了多列（如前端/后端计划完成时间）取最晚一个
		if d := extractDate(item.Fields[col]); d > deadline {
			deadline = d
		}
	}
	if deadline == "" && m.Deadline == "" {
		for _, k := range []string{"开发完成时间", "完成时间", "截止日期", "结束时间", "期望交付时间"} {
			if v := extractDate(item.Fields[k]); v != "" {
				deadline = v
				break
			}
		}
	}
	task.Deadline = deadline

	// 9. 进度 (Progress: 0-100)
	task.Progress = extractProgress(item.Fields, task.Status, config.SplitCols(m.Status)...)

	// 10. 所属模块 (Module): 优先自定义映射 -> 功能菜单 -> MVP -> 阶段 -> 所属模块 -> 模块
	module := firstText(item.Fields, config.SplitCols(m.Module))
	if module == "" {
		for _, k := range []string{"功能菜单", "MVP", "阶段", "所属模块", "模块", "业务域"} {
			if v := extractString(item.Fields[k]); v != "" {
				module = v
				break
			}
		}
	}
	if module == "" {
		module = "默认模块"
	}
	task.Module = module

	// 11. FS文档 (FSDocURL / FSDocName): 自动从多维表格开发清单中关联字段或链接提取
	fsDocURL, fsDocName := extractFSDoc(item.Fields)
	task.FSDocURL = fsDocURL
	task.FSDocName = fsDocName

	// 12. 父记录 (ParentRecordID): 多维表格自关联字段，取第一个关联的 record_id；指向自己视为无父记录
	parentCol := m.Parent
	if parentCol == "" {
		parentCol = "父记录"
	}
	if pid := extractLinkRecordID(item.Fields[parentCol]); pid != "" && pid != item.RecordID {
		task.ParentRecordID = pid
	}

	// 13. 排序 (SortOrder): 数字字段，工作台按它在同一父项内排序；序号 (SeqNo) 只用于首次分配工作台编号
	if m.Sort != "" { // 未配置排序字段：不读排序值，顺序按记录先后或页面表头排序
		task.SortOrder = extractNumber(item.Fields[m.Sort])
	}
	if m.Code != "" {
		if n := extractNumber(item.Fields[m.Code]); n > 0 {
			task.SeqNo = int(n)
		} else if n := extractNumber(item.Fields["序号"]); n > 0 {
			task.SeqNo = int(n)
		}
	}

	return task
}

// extractNumber 取数字字段值（数字或数字文本），取不到返回 0
func extractNumber(v interface{}) float64 {
	number, _ := firstCellValue(v, func(value any) (float64, bool) {
		f, err := strconv.ParseFloat(extractString(value), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	})
	return number
}

// firstCellValue walks lookup and formula results in their original order.
func firstCellValue[T any](value any, convert func(any) (T, bool)) (T, bool) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if out, ok := firstCellValue(item, convert); ok {
				return out, true
			}
		}
	case map[string]any:
		if inner, exists := v["value"]; exists {
			return firstCellValue(inner, convert)
		}
		return convert(v)
	default:
		return convert(v)
	}
	var zero T
	return zero, false
}

// UpdateRecordsNumber 批量把数字字段写回多维表格（一次请求，最多 500 条）；values 为 record_id → 数值
func (b *BitableService) UpdateRecordsNumber(fieldName string, values map[string]float64) error {
	if len(values) == 0 {
		return nil
	}
	field, appToken, realTableID, err := b.findFieldDef(fieldName)
	if err != nil {
		return err
	}
	if field.Type != fieldNumber {
		return fmt.Errorf("多维表格字段【%s】不是数字字段", field.FieldName)
	}
	ids := make([]string, 0, len(values))
	for id := range values {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for start := 0; start < len(ids); start += 500 {
		end := start + 500
		if end > len(ids) {
			end = len(ids)
		}
		records := make([]map[string]interface{}, 0, end-start)
		for _, id := range ids[start:end] {
			records = append(records, map[string]interface{}{
				"record_id": id,
				"fields":    map[string]interface{}{field.FieldName: values[id]},
			})
		}
		path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records/batch_update", url.PathEscape(appToken), url.PathEscape(realTableID))
		respBytes, err := b.client.DoRequest("POST", path, map[string]interface{}{"records": records})
		if err != nil {
			return fmt.Errorf("回写多维表格排序失败: %w", err)
		}
		var resp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(respBytes, &resp); err != nil {
			return fmt.Errorf("解析多维表格回写响应失败: %w", err)
		}
		if resp.Code != 0 {
			return fmt.Errorf("多维表格回写错误 [code=%d]: %s", resp.Code, resp.Msg)
		}
	}
	return nil
}

// extractLinkRecordID 从关联字段取第一个被关联记录的 record_id。兼容：
//   - {"link_record_ids":["rec1"]} / {"record_ids":["rec1"]}
//   - [{"record_ids":["rec1"],"text":"..."}] / [{"id":"rec1"}] / [{"record_id":"rec1"}]
//   - ["rec1"] / "rec1"
func extractLinkRecordID(v interface{}) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []interface{}:
		for _, it := range x {
			if id := extractLinkRecordID(it); id != "" {
				return id
			}
		}
	case map[string]interface{}:
		for _, k := range []string{"link_record_ids", "record_ids"} {
			if ids := stringList(x[k]); len(ids) > 0 {
				for _, id := range ids {
					if id = strings.TrimSpace(id); id != "" {
						return id
					}
				}
			}
		}
		for _, k := range []string{"record_id", "id"} {
			if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// assigneeColumns 负责人候选列（自定义映射优先，去重）
func (b *BitableService) assigneeColumns(m config.FieldMapping) []string {
	cols := config.SplitCols(m.Assignee)
	if len(cols) > 0 {
		return cols // 已配置负责人列（可多列）：只按配置读，不再混入其他猜测列
	}
	for _, col := range []string{"开发人员", "HAND负责人", "Yum负责人", "FS顾问", "测试顾问", "参与人", "负责人", "指派给", "Owner"} {
		cols = append(cols, col)
	}
	return cols
}

// resolveAssignee 解析人员/关联字段为姓名（逗号分隔）与 ID：有文本用文本，只有通讯录 record_id 时查缓存映射
func (b *BitableService) resolveAssignee(v interface{}) (name, id string) {
	names, ids, recordIDs := extractAssigneeParts(v)
	if len(names) == 0 && len(recordIDs) > 0 {
		b.memberMu.RLock()
		for _, rid := range recordIDs {
			if mem, ok := b.memberByRecord[rid]; ok && mem.Name != "" {
				names = append(names, mem.Name)
				if mem.OpenID != "" {
					ids = append(ids, mem.OpenID)
				}
			}
		}
		b.memberMu.RUnlock()
	}
	return cleanAndJoinNames(names), strings.Join(ids, ", ")
}

// recordsHaveBareLinks 是否有记录的负责人列只有关联 record_ids 而没有文本
func recordsHaveBareLinks(records []bitableRecordItem, cols []string) bool {
	for _, item := range records {
		for _, col := range cols {
			v := item.Fields[col]
			if v == nil {
				continue
			}
			names, _, recordIDs := extractAssigneeParts(v)
			if len(names) == 0 && len(recordIDs) > 0 {
				return true
			}
		}
	}
	return false
}

func extractFSDoc(fields map[string]interface{}) (string, string) {
	if fields == nil {
		return "", ""
	}

	// 1. 优先从候选列提取：FS文档、FS文档链接、FS链接、FS设计文档、FS说明书、FS、方案设计文档等
	candidateCols := []string{
		"FS文档", "FS文档链接", "FS链接", "FS设计文档", "FS说明书",
		"FS", "功能说明书", "方案设计文档", "设计文档", "方案文档", "业务方案",
	}
	for _, col := range candidateCols {
		if v, ok := fields[col]; ok && v != nil {
			if u, n := extractURLAndTitle(v); u != "" {
				if n == "" {
					n = "FS 功能设计文档"
				}
				return u, n
			}
		}
	}

	// 2. 遍历字段名包含 "FS" 或 "说明书" 且排除时间/顾问/状态等元数据的列
	for k, v := range fields {
		kUpper := strings.ToUpper(k)
		if (strings.Contains(kUpper, "FS") || strings.Contains(kUpper, "说明书") || strings.Contains(kUpper, "设计文档")) && v != nil {
			if strings.Contains(k, "时间") || strings.Contains(k, "顾问") || strings.Contains(k, "状态") || strings.Contains(k, "人员") {
				continue
			}
			if u, n := extractURLAndTitle(v); u != "" {
				if n == "" {
					n = k
				}
				return u, n
			}
		}
	}

	// 3. 兜底从备注中探测云文档链接
	if v, ok := fields["备注"]; ok && v != nil {
		if s := extractString(v); s != "" {
			urlRe := regexp.MustCompile(`https?://[^\s)\]>"']+`)
			if loc := urlRe.FindString(s); loc != "" && (strings.Contains(loc, "feishu.cn") || strings.Contains(loc, "larksuite.com") || strings.Contains(loc, "doc")) {
				return loc, "备注关联设计文档"
			}
		}
	}

	return "", ""
}

func extractURLAndTitle(v interface{}) (string, string) {
	if v == nil {
		return "", ""
	}
	switch val := v.(type) {
	case string:
		s := strings.TrimSpace(val)
		if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
			return s, ""
		}
		urlRe := regexp.MustCompile(`https?://[^\s)\]>"']+`)
		if loc := urlRe.FindString(s); loc != "" {
			return loc, ""
		}
	case map[string]interface{}:
		link, _ := val["link"].(string)
		if link == "" {
			link, _ = val["url"].(string)
		}
		text, _ := val["text"].(string)
		if text == "" {
			text, _ = val["name"].(string)
		}
		if link != "" {
			return strings.TrimSpace(link), strings.TrimSpace(text)
		}
		if text != "" {
			if strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
				return text, ""
			}
		}
	case []interface{}:
		for _, it := range val {
			u, t := extractURLAndTitle(it)
			if u != "" {
				return u, t
			}
		}
	}
	return "", ""
}

func cleanAndJoinNames(names []string) string {
	seen := make(map[string]bool)
	var list []string
	for _, n := range names {
		for _, part := range strings.Split(n, ",") {
			part = strings.TrimSpace(part)
			if part != "" && !seen[part] {
				seen[part] = true
				list = append(list, part)
			}
		}
	}
	return strings.Join(list, ", ")
}

func getDefaultSchemaFields(cfg *config.AppConfig) []model.BitableField {
	m := cfg.Bitable.FieldMapping
	var out []model.BitableField
	add := func(spec, uiType string, primary bool) {
		cols := config.SplitCols(spec)
		if len(cols) == 0 && spec != "" {
			cols = []string{spec}
		}
		for _, c := range cols {
			out = append(out, model.BitableField{FieldName: c, UIType: uiType, IsPrimary: primary})
		}
	}
	add(m.Code, "Text", true)
	add(m.Title, "Text", false)
	add(m.Status, "SingleSelect", false)
	add(m.Priority, "SingleSelect", false)
	add(m.Assignee, "User", false)
	add(m.Deadline, "DateTime", false)
	add(m.Module, "Text", false)
	add(m.Description, "Text", false)
	return out
}

// 辅助字段解析方法
func extractString(v interface{}) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return strconv.FormatInt(i, 10)
		}
		if n, err := val.Float64(); err == nil {
			return strconv.FormatFloat(n, 'f', -1, 64)
		}
		return ""
	case []any:
		if isTextSegments(val) {
			return strings.Join(cellParts(val), "")
		}
		text, _ := firstCellValue(val, bitableCellText)
		return text
	case map[string]any:
		text, _ := firstCellValue(val, bitableCellText)
		return text
	}
	return ""
}

func bitableCellText(v any) (string, bool) {
	if cell, ok := v.(map[string]any); ok {
		for _, key := range []string{"text", "name"} {
			if text, ok := cell[key].(string); ok && strings.TrimSpace(text) != "" {
				return strings.TrimSpace(text), true
			}
		}
		return "", false
	}
	text := extractString(v)
	return text, text != ""
}

// stringList 将 []interface{} / []string 中的非空字符串取出
func stringList(v interface{}) []string {
	var out []string
	switch arr := v.(type) {
	case []interface{}:
		for _, it := range arr {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range arr {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}

// extractAssigneeParts 解析人员字段 / 关联字段 / 文本：
//   - 人员字段：[{"id":"ou_x","name":"张三"}] → names + ids(open_id)
//   - 关联字段：[{"record_ids":["rec1"],"text":"张三","text_arr":["张三"],"table_id":"tbl"}]（优先 text_arr，其次 text）
//     或 {"link_record_ids":["rec1"]}（只有 record_ids，交由调用方按通讯录映射）
//   - 纯文本：原样作为姓名
func extractAssigneeParts(v interface{}) (names, ids, recordIDs []string) {
	if v == nil {
		return nil, nil, nil
	}
	fromMap := func(m map[string]interface{}) {
		var local []string
		if n, ok := m["name"].(string); ok && strings.TrimSpace(n) != "" {
			local = append(local, strings.TrimSpace(n))
		} else if arr := stringList(m["text_arr"]); len(arr) > 0 {
			local = append(local, arr...)
		} else if t, ok := m["text"].(string); ok && strings.TrimSpace(t) != "" {
			local = append(local, strings.TrimSpace(t))
		}
		names = append(names, local...)
		if uid, ok := m["id"].(string); ok && uid != "" {
			ids = append(ids, uid)
		}
		recordIDs = append(recordIDs, stringList(m["record_ids"])...)
		recordIDs = append(recordIDs, stringList(m["link_record_ids"])...)
	}
	switch val := v.(type) {
	case string:
		if s := strings.TrimSpace(val); s != "" {
			names = append(names, s)
		}
	case []interface{}:
		for _, item := range val {
			if m, ok := item.(map[string]interface{}); ok {
				fromMap(m)
			} else if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				names = append(names, strings.TrimSpace(s))
			}
		}
	case map[string]interface{}:
		fromMap(val)
	default:
		names = append(names, fmt.Sprintf("%v", v))
	}
	return names, ids, recordIDs
}

func extractProgress(fields map[string]interface{}, status model.TaskStatus, statusCols ...string) int {
	if fields != nil {
		// 1. 优先从专门的进度字段提取 (如 进度, 开发进度)
		for _, k := range []string{"进度", "开发进度", "完成度", "Percent"} {
			if v, ok := fields[k]; ok && v != nil {
				switch val := v.(type) {
				case float64:
					if val <= 1.0 && val > 0 {
						return int(val * 100)
					}
					return int(val)
				case int:
					return val
				case string:
					s := strings.TrimSpace(strings.TrimSuffix(val, "%"))
					if p, err := strconv.Atoi(s); err == nil {
						return p
					}
				}
			}
		}

		// 2. 从开发状态或阶段文本中提取百分比（例如 "进行中 50%"）
		for _, k := range append(append([]string{}, statusCols...), "开发状态", "状态") {
			if v, ok := fields[k]; ok && v != nil {
				str := extractString(v)
				if idx := strings.Index(str, "%"); idx != -1 {
					start := idx - 1
					for start >= 0 && (str[start] >= '0' && str[start] <= '9') {
						start--
					}
					numStr := str[start+1 : idx]
					if p, err := strconv.Atoi(numStr); err == nil {
						return p
					}
				}
			}
		}
	}

	// 3. 根据研发状态基准推断
	switch status {
	case model.StatusPending:
		return 0
	case model.StatusInProgress:
		return 40
	case model.StatusReview:
		return 80
	case model.StatusDone:
		return 100
	case model.StatusBlocked:
		return 15
	default:
		return 0
	}
}

func extractDate(v interface{}) string {
	if text, ok := v.(string); ok {
		return strings.TrimSpace(text) // compatibility for direct text date columns
	}
	date, _ := firstCellValue(v, func(value any) (string, bool) {
		text, ok := bitableCellText(value)
		if !ok {
			return "", false
		}
		if ms, err := strconv.ParseInt(text, 10, 64); err == nil {
			return time.UnixMilli(ms).In(cstZone).Format("2006-01-02"), true
		}
		for _, layout := range []string{"2006-01-02", "2006/01/02", "2006-01-02 15:04", time.RFC3339} {
			if t, err := time.ParseInLocation(layout, text, cstZone); err == nil {
				return t.In(cstZone).Format("2006-01-02"), true
			}
		}
		return "", false
	})
	return date
}

var priorityRe = regexp.MustCompile(`(?i)\bP\s*([0-3])\b`)

// normalizePriority 将优先级文本规范为 P0~P3，无法解析返回空串
func normalizePriority(v string) string {
	m := priorityRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return ""
	}
	return "P" + m[1]
}

func containsAny(s string, kws ...string) bool {
	for _, kw := range kws {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

// ParseStatusText 解析多维表格「开发状态」等中文状态文本为内部状态。
// 真实「开发状态」选项映射：未开始→pending；进行中 10%…90%→in_progress；已完成→done；
// 暂缓 / 已延迟 / 已取消→blocked；不涉及→done（该开发项无需开发，视为已结清，不计入待办/进行中）；空值→pending。
func ParseStatusText(s string) model.TaskStatus {
	return parseStatusFromChinese(s)
}

// parseStatusFromChinese 解析多维表格状态文本：先匹配具体词，最后才匹配「待」
func parseStatusFromChinese(raw string) model.TaskStatus {
	s := strings.TrimSpace(strings.ToLower(raw))
	switch {
	case s == "":
		return model.StatusPending
	case isPercentOnly(s):
		switch s {
		case "0%":
			return model.StatusPending
		case "100%":
			return model.StatusDone
		default:
			return model.StatusInProgress
		}
	case strings.Contains(s, "不涉及"):
		return model.StatusDone
	case containsAny(s, "挂起", "暂停", "暂缓", "阻塞", "搁置", "延迟", "延期", "取消", "block", "cancel"):
		return model.StatusBlocked
	case containsAny(s, "已完成", "已上线", "已验收", "已交付", "done") ||
		(strings.Contains(s, "完成") && !containsAny(s, "未完成", "待完成")) ||
		(strings.Contains(s, "上线") && !strings.Contains(s, "待上线")):
		return model.StatusDone
	case containsAny(s, "测试", "提测", "联调", "评审", "审核", "review", "test"):
		return model.StatusReview
	case containsAny(s, "开发中", "进行中", "处理中", "进行", "progress", "doing"):
		return model.StatusInProgress
	case containsAny(s, "待", "未开始", "未完成", "草稿", "pending", "todo"):
		return model.StatusPending
	default:
		return model.StatusInProgress
	}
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
		return "进行中"
	}
}

// firstText 按顺序取多个列里第一个非空的文字
func firstText(fields map[string]interface{}, cols []string) string {
	for _, c := range cols {
		if v := extractString(fields[c]); v != "" {
			return v
		}
	}
	return ""
}

// isPercentOnly 形如「30%」的纯百分比状态值
func isPercentOnly(s string) bool {
	if !strings.HasSuffix(s, "%") || len(s) < 2 {
		return false
	}
	_, err := strconv.Atoi(strings.TrimSuffix(s, "%"))
	return err == nil
}
