package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

// 可配置清单：定义存 store，页面只读本地缓存；后台每 5 分钟逐个清单拉取，手工同步立即异步触发。

const listSyncInterval = 1 * time.Minute

// listSyncTimeout 单个清单一次同步的上限（超时只记错误，不影响其他清单）
const listSyncTimeout = 3 * time.Minute

// ListDefInput 新增 / 修改清单的请求体。Editable / AllowDispatch 为 nil 时取默认（新增）或保持不变（修改）。
type ListDefInput struct {
	Name           string  `json:"name"`
	Icon           string  `json:"icon"`
	URL            string  `json:"url"`
	SummaryField   *string `json:"summary_field"`
	TitleField     string  `json:"title_field"`
	AssigneeField  *string `json:"assignee_field"`
	ParentField    *string `json:"parent_field"`
	PromptTemplate string  `json:"prompt_template"`
	Editable       *bool   `json:"editable"`
	AllowDispatch  *bool   `json:"allow_dispatch"`
}

// listSyncState 清单同步单飞状态与失败退避冷却状态
type listSyncState struct {
	mu         sync.Mutex
	running    map[string]bool
	done       map[string]chan struct{}
	failCount  map[string]int
	nextAutoAt map[string]time.Time
}

func (s *WorkbenchService) listState() *listSyncState {
	s.listInitOnce.Do(func() {
		s.listSync = &listSyncState{
			running:    map[string]bool{},
			done:       map[string]chan struct{}{},
			failCount:  map[string]int{},
			nextAutoAt: map[string]time.Time{},
		}
	})
	return s.listSync
}

func listSyncBackoff(fails int) time.Duration {
	switch {
	case fails <= 1:
		return 2 * time.Minute
	case fails == 2:
		return 5 * time.Minute
	default:
		return 10 * time.Minute
	}
}

// ListDefs 全部清单定义（按 order）
func (s *WorkbenchService) ListDefs() []*model.ListDef { return s.store.ListListDefs() }

// GetListDef 单个清单定义
func (s *WorkbenchService) GetListDef(id string) *model.ListDef { return s.store.GetListDef(id) }

func (s *WorkbenchService) ensureDevelopmentList() error {
	snap := s.cfg.Snapshot()
	if prior := s.store.GetListDef(model.DevListID); prior != nil {
		// 数据表以项目配置为准（菜单管理里改开发清单数据表时会同步写回项目配置）
		if prior.AppToken == snap.Bitable.AppToken && prior.TableID == snap.Bitable.TableID && prior.ViewID == snap.Bitable.ViewID {
			return nil
		}
		_, err := s.store.UpdateListDef(prior.ID, func(item *model.ListDef) {
			item.AppToken, item.TableID, item.ViewID = snap.Bitable.AppToken, snap.Bitable.TableID, snap.Bitable.ViewID
		})
		return err
	}
	// 首次创建：标题、负责人、父子关联字段从旧的字段映射带入一次，之后只在菜单管理里维护
	fm := snap.Bitable.FieldMapping
	def := model.ListDef{Kind: model.ListKindDevelopment, Name: "开发清单", AppToken: snap.Bitable.AppToken,
		TableID: snap.Bitable.TableID, ViewID: snap.Bitable.ViewID, TitleField: strings.TrimSpace(fm.Title),
		AssigneeField: strings.TrimSpace(fm.Assignee), ParentField: strings.TrimSpace(fm.Parent),
		Order: 1, Editable: true, AllowDispatch: true}
	_, err := s.store.CreateListDef(def)
	return err
}

// ListData 清单本地缓存（立即返回，不访问飞书），syncing=当前是否在同步
func (s *WorkbenchService) ListData(id string) (*model.ListCache, bool, error) {
	def := s.store.GetListDef(id)
	if def == nil {
		return nil, false, ErrListNotFound
	}
	st := s.listState()
	st.mu.Lock()
	running := st.running[id]
	st.mu.Unlock()
	return s.store.GetListCache(id), running, nil
}

// ListRecordShareURL queries the link with the active user's Feishu permissions.
func (s *WorkbenchService) ListRecordShareURL(listID, recordID string) (string, error) {
	def := s.GetListDef(listID)
	if def == nil {
		return "", ErrListNotFound
	}
	return s.bitableService.RecordShareURL(def.AppToken, def.TableID, recordID)
}

// ErrListNotFound 清单不存在
var ErrListNotFound = errors.New("清单不存在")

// resolveListLink 解析链接得到 app_token / table / view；知识库链接以 openID 身份调 get_node。
// 供尚未持有 actorMu 的调用方使用：内部自己用 WithActor 装载该用户的个人令牌。
func (s *WorkbenchService) resolveListLink(raw, openID string) (feishu.BitableLink, error) {
	return s.resolveListLinkWith(raw, openID, false)
}

// resolveListLinkLocked 同 resolveListLink，但调用方已持有 actorMu（HTTP 请求中间件按登录用户装的锁）。
// 此时令牌已经切到调用者本人，不能再套 WithActor：sync.Mutex 不可重入，同一 goroutine 二次加锁会把
// 整把锁永久占死——2026-11-13 生产上「用知识库链接新增清单」就是这样把登录回调一起挂死的。
func (s *WorkbenchService) resolveListLinkLocked(raw string) (feishu.BitableLink, error) {
	return s.resolveListLinkWith(raw, "", true)
}

func (s *WorkbenchService) resolveListLinkWith(raw, openID string, lockHeld bool) (feishu.BitableLink, error) {
	l, err := feishu.ParseBitableLink(raw)
	if err != nil {
		return l, err
	}
	if l.WikiNode == "" {
		return l, nil
	}
	resolve := s.wikiResolveFn
	if resolve == nil {
		snap := s.cfg.Snapshot()
		if isOffline(&snap) {
			return l, fmt.Errorf("离线 / mock 模式无法解析知识库链接，请改用 /base/ 链接")
		}
		if lockHeld {
			resolve = func(node, _ string) (string, error) {
				return s.bitableService.ResolveWikiNode(node)
			}
		} else {
			resolve = func(node, id string) (string, error) {
				var tok string
				var rerr error
				s.WithActor(id, func() { tok, rerr = s.bitableService.ResolveWikiNode(node) })
				return tok, rerr
			}
		}
	}
	tok, err := resolve(l.WikiNode, openID)
	if err != nil {
		return l, err
	}
	l.AppToken = tok
	return l, nil
}

func normListName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" {
		return "", fmt.Errorf("名称不能为空")
	}
	if len([]rune(n)) > 20 {
		return "", fmt.Errorf("名称不超过 20 字")
	}
	return n, nil
}

// CreateList 新增清单并立即触发一次同步。
// 调用方须持有 actorMu（HTTP 请求中间件已按登录用户加锁并装载令牌），故这里用 resolveListLinkLocked。
func (s *WorkbenchService) CreateList(actor Actor, in ListDefInput) (*model.ListDef, error) {
	name, err := normListName(in.Name)
	if err != nil {
		return nil, err
	}
	l, err := s.resolveListLinkLocked(in.URL)
	if err != nil {
		return nil, err
	}
	d := model.ListDef{
		Name: name, Icon: strings.TrimSpace(in.Icon), AppToken: l.AppToken, TableID: l.TableID, ViewID: l.ViewID,
		TitleField: strings.TrimSpace(in.TitleField), PromptTemplate: strings.TrimSpace(in.PromptTemplate),
		AllowDispatch: true, SourceURL: strings.TrimSpace(in.URL),
	}
	if in.SummaryField != nil {
		d.SummaryField = strings.TrimSpace(*in.SummaryField)
		if d.SummaryField != "" {
			if s.cfg.Snapshot().Server.Mock {
				return nil, fmt.Errorf("离线模拟模式无法验证回写字段")
			}
			fields, err := s.bitableService.FetchGenericFields(l.AppToken, l.TableID)
			if err != nil {
				return nil, err
			}
			if !hasSummaryField(fields, d.SummaryField) {
				return nil, fmt.Errorf("请选择数据表中的可写文本字段")
			}
		}
	}
	if in.Editable != nil {
		d.Editable = *in.Editable
	}
	if in.AllowDispatch != nil {
		d.AllowDispatch = *in.AllowDispatch
	}
	out, err := s.store.CreateListDef(d)
	if err != nil {
		return nil, err
	}
	s.TriggerListSync(out.ID, actor.OpenID)
	return out, nil
}

// UpdateList 修改清单；URL 为空表示不改数据表。保存后立即触发一次同步。
// 调用方须持有 actorMu（HTTP 请求中间件已按登录用户加锁并装载令牌），故这里用 resolveListLinkLocked。
func (s *WorkbenchService) UpdateList(actor Actor, id string, in ListDefInput) (*model.ListDef, error) {
	current := s.store.GetListDef(id)
	if current == nil {
		return nil, ErrListNotFound
	}
	dev := current.Kind == model.ListKindDevelopment
	name := current.Name
	if !dev { // 开发清单名称固定
		n, err := normListName(in.Name)
		if err != nil {
			return nil, err
		}
		name = n
	}
	var link *feishu.BitableLink
	if strings.TrimSpace(in.URL) != "" {
		l, err := s.resolveListLinkLocked(in.URL)
		if err != nil {
			return nil, err
		}
		link = &l
	}
	var summaryField *string
	if in.SummaryField != nil {
		name := strings.TrimSpace(*in.SummaryField)
		if name != "" {
			if link != nil && (link.AppToken != current.AppToken || link.TableID != current.TableID) {
				return nil, fmt.Errorf("请先保存新数据表并完成同步，再选择会话总结回写字段")
			}
			if name != current.SummaryField && !hasSummaryField(s.store.GetListCache(id).Fields, name) {
				return nil, fmt.Errorf("请选择数据表中的可写文本字段")
			}
		}
		summaryField = &name
	}
	out, err := s.store.UpdateListDef(id, func(d *model.ListDef) {
		d.Name = name
		d.Icon = strings.TrimSpace(in.Icon)
		d.TitleField = strings.TrimSpace(in.TitleField)
		if in.AssigneeField != nil {
			d.AssigneeField = strings.TrimSpace(*in.AssigneeField)
		}
		if in.ParentField != nil {
			d.ParentField = strings.TrimSpace(*in.ParentField)
		}
		d.PromptTemplate = strings.TrimSpace(in.PromptTemplate)
		if in.Editable != nil {
			d.Editable = *in.Editable
		}
		if in.AllowDispatch != nil {
			d.AllowDispatch = *in.AllowDispatch
		}
		if summaryField != nil {
			d.SummaryField = *summaryField
		}
		if link != nil {
			if d.AppToken != link.AppToken || d.TableID != link.TableID {
				d.SummaryField = ""
			}
			d.AppToken, d.TableID, d.ViewID = link.AppToken, link.TableID, link.ViewID
			d.SourceURL = strings.TrimSpace(in.URL)
		}
	})
	if err != nil {
		return nil, err
	}
	if dev && link != nil {
		// 开发清单的数据表同时是项目的多维表格数据源（「开发任务」表、通讯录等同一 base），写回项目配置
		req := s.cfg.ToSafeWeb()
		req.Bitable.AppToken, req.Bitable.TableID, req.Bitable.ViewID = link.AppToken, link.TableID, link.ViewID
		if err := s.SaveProjectSettings(req); err != nil {
			return nil, err
		}
	}
	s.TriggerListSync(id, actor.OpenID)
	return out, nil
}

// DeleteList 删除清单及其缓存
func (s *WorkbenchService) DeleteList(id string) error {
	if def := s.store.GetListDef(id); def != nil && def.Kind == model.ListKindDevelopment {
		return fmt.Errorf("请在项目配置中维护开发数据源")
	}
	if err := s.store.DeleteListDef(id); err != nil {
		return ErrListNotFound
	}
	return nil
}

// ReorderLists 按 ID 顺序重排菜单
func (s *WorkbenchService) ReorderLists(ids []string) error { return s.store.ReorderListDefs(ids) }

// TriggerListSync 异步同步一个清单；已在同步时不重复启动。返回本次是否新启动。
func (s *WorkbenchService) TriggerListSync(id, openID string) bool {
	st := s.listState()
	st.mu.Lock()
	if st.running[id] {
		st.mu.Unlock()
		return false
	}
	st.running[id] = true
	ch := make(chan struct{})
	st.done[id] = ch
	st.mu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("⚠️ 清单 %s 同步异常: %v", id, r)
				_ = s.store.SaveListError(id, fmt.Sprintf("同步异常: %v", r), time.Now())
			}
			st.mu.Lock()
			delete(st.running, id)
			delete(st.done, id)
			st.mu.Unlock()
			close(ch)
		}()
		s.syncListOnce(id, openID)
	}()
	return true
}

// WaitListSync 等待清单当前这轮同步结束（最多 timeout）；没有在同步则立即返回 true
func (s *WorkbenchService) WaitListSync(id string, timeout time.Duration) bool {
	st := s.listState()
	st.mu.Lock()
	ch := st.done[id]
	st.mu.Unlock()
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	case <-time.After(timeout):
		return false
	}
}

// syncListOnce 拉取一个清单并落盘（成功替换数据，失败只记错误、保留旧数据）
func (s *WorkbenchService) syncListOnce(id, openID string) {
	def := s.store.GetListDef(id)
	if def == nil {
		return
	}
	fetch := s.listFetchFn
	if fetch == nil {
		s.syncListRemote(*def, openID)
		return
	}
	type result struct {
		fields  []model.ListField
		records []model.ListRecord
		err     error
	}
	ch := make(chan result, 1)
	go func() {
		f, r, err := fetch(*def, openID)
		ch <- result{f, r, err}
	}()
	var res result
	select {
	case res = <-ch:
	case <-time.After(listSyncTimeout):
		res.err = fmt.Errorf("同步超时（超过 %s）", listSyncTimeout)
	}
	s.saveListSync(*def, res.fields, res.records, res.err)
}

func (s *WorkbenchService) saveListSync(def model.ListDef, fields []model.ListField, records []model.ListRecord, err error) {
	s.saveListSyncIncremental(def, 0, true, fields, records, err)
}

func (s *WorkbenchService) saveListSyncIncremental(def model.ListDef, revision int64, changed bool, fields []model.ListField, records []model.ListRecord, err error) {
	now := time.Now()
	st := s.listState()
	if err != nil {
		st.mu.Lock()
		st.failCount[def.ID]++
		st.nextAutoAt[def.ID] = now.Add(listSyncBackoff(st.failCount[def.ID]))
		st.mu.Unlock()
		log.Printf("清单「%s」同步失败: %v", def.Name, err)
		_ = s.store.SaveListError(def.ID, err.Error(), now)
		return
	}
	st.mu.Lock()
	delete(st.failCount, def.ID)
	delete(st.nextAutoAt, def.ID)
	st.mu.Unlock()
	if !changed {
		if err := s.store.TouchListSynced(def.ID, revision, now); err != nil {
			log.Printf("清单「%s」刷新同步时间失败: %v", def.Name, err)
		}
		return
	}
	if err := s.store.SaveListSyncResult(def.ID, revision, fields, records, now); err != nil {
		log.Printf("清单「%s」保存失败: %v", def.Name, err)
	}
}

// listIdentity uses the authorized requester for manual refresh and the system administrator for background refresh.
func (s *WorkbenchService) listIdentity(openID string) string {
	if openID != "" && s.accountStore.GetUserAuthByOpenID(openID) != nil {
		return openID
	}
	return model.SeedAdminOpenID
}

// syncListRemote runs per-list sync using an isolated per-actor client when available
// so slow large-table pagination never blocks global actorMu for unrelated workspace operations.
func (s *WorkbenchService) syncListRemote(def model.ListDef, openID string) {
	if s.cfg.Snapshot().Server.Mock {
		s.saveListSync(def, nil, nil, fmt.Errorf("mock 模式下不连接飞书，无法同步清单"))
		return
	}
	if strings.TrimSpace(def.AppToken) == "" || strings.TrimSpace(def.TableID) == "" {
		return
	}
	who := s.listIdentity(openID)
	if ac, err := s.actorClientFor(who); err == nil {
		current := s.store.GetListDef(def.ID)
		if current == nil || strings.TrimSpace(current.AppToken) == "" || strings.TrimSpace(current.TableID) == "" {
			return
		}
		prev := s.store.GetListCache(current.ID)
		rev, changed, fields, records, fetchErr := feishu.NewBitableService(ac, s.cfg).FetchGenericTableIncremental(current.AppToken, current.TableID, current.ViewID, prev)
		s.saveListSyncIncremental(*current, rev, changed, fields, records, fetchErr)
		return
	}
	s.WithActor(who, func() {
		current := s.store.GetListDef(def.ID)
		if current == nil || strings.TrimSpace(current.AppToken) == "" || strings.TrimSpace(current.TableID) == "" {
			return
		}
		prev := s.store.GetListCache(current.ID)
		rev, changed, fields, records, err := s.bitableService.FetchGenericTableIncremental(current.AppToken, current.TableID, current.ViewID, prev)
		s.saveListSyncIncremental(*current, rev, changed, fields, records, err)
	})
}

// SyncAllLists 逐个触发全部清单同步（每个清单独立 goroutine，同一清单不并发；连续失败清单进入退避冷却）
func (s *WorkbenchService) SyncAllLists() {
	if !s.cfg.Snapshot().Bitable.Enabled {
		return
	}
	now := time.Now()
	st := s.listState()
	for _, d := range s.store.ListListDefs() {
		if strings.TrimSpace(d.AppToken) == "" || strings.TrimSpace(d.TableID) == "" {
			continue
		}
		st.mu.Lock()
		nextAt := st.nextAutoAt[d.ID]
		st.mu.Unlock()
		if !nextAt.IsZero() && now.Before(nextAt) {
			continue
		}
		s.TriggerListSync(d.ID, "")
	}
}

// StartListSyncLoop 启动后先同步一次，之后每 5 分钟同步全部清单，ctx 取消后退出
func (s *WorkbenchService) StartListSyncLoop(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(listSyncInterval)
		defer ticker.Stop()
		for {
			s.SyncAllLists()
			for _, p := range s.ListProjects() {
				if p.ID == "default" {
					continue
				}
				ws, _, err := s.ProjectService(p.ID)
				if err != nil {
					log.Printf("加载项目 %s 失败：%v", p.ID, err)
					continue
				}
				ws.triggerBitableRefresh()
				ws.SyncAllLists()
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// resolveSourceItems 整理发起会话时选中的可配置清单条目：清单须存在；标题为空时按清单标题字段从本地缓存补齐
func (s *WorkbenchService) resolveSourceItems(in []model.SourceItem) ([]model.SourceItem, error) {
	items := model.NormalizeSourceItems(in)
	for i := range items {
		def := s.store.GetListDef(items[i].ListID)
		if def == nil {
			return nil, fmt.Errorf("%w: %s", ErrListNotFound, items[i].ListID)
		}
		if items[i].Title == "" {
			cache, _, _ := s.ListData(def.ID)
			items[i].Title = listRecordTitle(def, cache, items[i].RecordID)
		}
	}
	return items, nil
}

// ListItem 跨清单候选条目（新建会话弹窗「关联条目」用）
type ListItem struct {
	ListID     string `json:"list_id"`
	ListName   string `json:"list_name"`
	RecordID   string `json:"record_id"`
	Title      string `json:"title"`
	TitleField string `json:"title_field"`
	Seq        int    `json:"seq"` // 在清单缓存中的位置（1 起）
}

// AllListItems 全部可配置清单本地缓存条目（按清单菜单顺序）
func (s *WorkbenchService) AllListItems() []ListItem {
	var out []ListItem
	for _, def := range s.store.ListListDefs() {
		cache, _, _ := s.ListData(def.ID)
		if cache == nil {
			continue
		}
		tf := listTitleField(def, cache.Fields)
		for i, r := range cache.Records {
			t := strings.TrimSpace(r.Fields[tf])
			if t == "" {
				t = fmt.Sprintf("%s #%d", def.Name, i+1)
			}
			out = append(out, ListItem{ListID: def.ID, ListName: def.Name, RecordID: r.RecordID, Title: t, TitleField: tf, Seq: i + 1})
		}
	}
	return out
}

// listTitleField 与前端 glTitleField 同口径：配置的标题字段 > 第一个文本字段 > 主字段 > 第一个字段
func listTitleField(def *model.ListDef, fields []model.ListField) string {
	if def != nil && def.TitleField != "" {
		for _, f := range fields {
			if f.Name == def.TitleField {
				return f.Name
			}
		}
	}
	for _, f := range fields {
		if f.Type == 1 {
			return f.Name
		}
	}
	for _, f := range fields {
		if f.Primary {
			return f.Name
		}
	}
	if len(fields) > 0 {
		return fields[0].Name
	}
	return ""
}

func listRecordTitle(def *model.ListDef, cache *model.ListCache, recordID string) string {
	if cache == nil {
		return ""
	}
	tf := listTitleField(def, cache.Fields)
	for _, r := range cache.Records {
		if r.RecordID == recordID {
			return strings.TrimSpace(r.Fields[tf])
		}
	}
	return ""
}

// MultiItemTitle 多条目会话默认标题：「<首条标题截断>等N项」，总长不超过 20 字
func MultiItemTitle(first string, n int) string {
	suffix := fmt.Sprintf("等%d项", n)
	room := 80 - len([]rune(suffix))
	r := []rune(strings.TrimSpace(first))
	if len(r) > room {
		r = r[:room]
	}
	return string(r) + suffix
}

// ---------- 可配置清单的记录编辑（写回对应多维表格） ----------

// ErrListNotEditable 清单没有开启「允许编辑」
var ErrListNotEditable = errors.New("该清单未开启编辑")

// ListFieldEditable 清单字段能否在页面编辑：文本 / 数字 / 日期 / 单选，且不是多维表格里的只读字段
// （创建时间、创建人、公式等由飞书生成，写不进去）。
func ListFieldEditable(f model.ListField) bool {
	if f.ReadOnly || f.Type == 3001 || f.UIType == "Button" {
		return false
	}
	switch f.Type {
	case 1, 2, 3, 5, 11:
		return true
	}
	switch f.UIType {
	case "Text", "Number", "SingleSelect", "DateTime", "User":
		return true
	}
	return false
}

func listFieldAsBitable(f model.ListField) model.BitableField {
	return model.BitableField{FieldName: f.Name, Type: f.Type, UIType: f.UIType, Multiple: f.Multiple, Options: f.Options}
}

// listDisplayValue 把转换后的写回值转成清单缓存里展示用的文本
func listDisplayValue(v interface{}) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int64:
		return time.UnixMilli(x).In(cellTZ).Format("2006-01-02")
	}
	return fmt.Sprint(v)
}

// UpdateListRecord 修改清单里一条记录的若干字段：先写回飞书多维表格，成功后更新本地缓存并落盘。
// 只有清单开启了「允许编辑」、且字段是文本 / 数字 / 日期 / 单选时才允许改。
// 调用方须持有 actorMu（HTTP 中间件已按登录用户装载个人令牌）。
func (s *WorkbenchService) UpdateListRecord(defID, recordID string, values map[string]string) (*model.ListRecord, error) {
	def := s.store.GetListDef(defID)
	if def == nil {
		return nil, ErrListNotFound
	}
	if !def.Editable {
		return nil, ErrListNotEditable
	}
	cache := s.store.GetListCache(defID)
	if cache == nil {
		return nil, fmt.Errorf("清单还没有同步过，无法编辑")
	}
	idx := -1
	for i, r := range cache.Records {
		if r.RecordID == recordID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("记录不存在: %s", recordID)
	}
	remote, local, userIDs, err := s.listRecordValuesWithUsers(cache.Fields, values, false)
	if err != nil {
		return nil, err
	}
	if len(remote) == 0 {
		return nil, fmt.Errorf("%w：请填写至少一个可编辑字段", ErrListRecordInput)
	}
	write := s.listWriteFn
	if write == nil {
		if s.bitableService == nil {
			return nil, fmt.Errorf("未配置飞书应用，无法回写多维表格")
		}
		write = s.bitableService.UpdateRecordFieldsIn
	}
	if err := write(def.AppToken, def.TableID, recordID, remote); err != nil {
		return nil, err
	}
	rec := cache.Records[idx]
	if rec.Fields == nil {
		rec.Fields = make(map[string]string)
	}
	for k, v := range local {
		rec.Fields[k] = v
	}
	for k, ids := range userIDs {
		if len(ids) == 0 {
			delete(rec.UserIDs, k)
			continue
		}
		if rec.UserIDs == nil {
			rec.UserIDs = make(map[string][]string)
		}
		rec.UserIDs[k] = append([]string(nil), ids...)
	}
	if s.listWriteFn == nil && s.bitableService != nil && feishu.HasComputedListFields(cache.Fields) {
		if fresh, readErr := s.bitableService.FetchSingleGenericRecord(def.AppToken, def.TableID, recordID, cache.Fields); readErr != nil {
			log.Printf("⚠️ 更新记录后回读公式字段失败 (%s): %v", recordID, readErr)
		} else {
			for k, v := range feishu.MergeComputedListFields(&rec, fresh, cache.Fields) {
				local[k] = v
			}
		}
	}
	if err := s.store.UpdateCachedListRecordWithUsers(defID, recordID, local, userIDs); err != nil {
		log.Printf("⚠️ 清单「%s」编辑后保存本地缓存失败: %v", def.Name, err)
	}
	out := rec
	return &out, nil
}
