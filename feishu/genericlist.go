package feishu

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// BitableLink 从多维表格链接解析出的定位信息。WikiNode 非空表示是知识库链接，app_token 需用 ResolveWikiNode 换取。
type BitableLink struct {
	AppToken string
	TableID  string
	ViewID   string
	WikiNode string
}

// ParseBitableLink 解析 /base/<app_token>?table=<tbl>&view=<vew> 或 /wiki/<node>?table=…；不联网
func ParseBitableLink(raw string) (BitableLink, error) {
	raw = strings.TrimSpace(raw)
	l, ok := ParseFeishuLink(raw)
	if !ok || (l.Kind != "bitable" && l.Kind != "wiki") {
		return BitableLink{}, fmt.Errorf("不是飞书多维表格链接（需为 /base/… 或 /wiki/… 链接）")
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	out := BitableLink{TableID: strings.TrimSpace(q.Get("table")), ViewID: strings.TrimSpace(q.Get("view"))}
	if l.Kind == "wiki" {
		out.WikiNode = l.Token
	} else {
		out.AppToken = l.Token
	}
	if !strings.HasPrefix(out.TableID, "tbl") {
		return BitableLink{}, fmt.Errorf("链接中缺少数据表参数 table=tbl…，请在多维表格里打开具体数据表后复制链接")
	}
	if out.ViewID != "" && !strings.HasPrefix(out.ViewID, "vew") {
		out.ViewID = ""
	}
	return out, nil
}

// ResolveWikiNode 知识库节点 → 多维表格 app_token（obj_type 必须是 bitable）。使用当前身份。
func (b *BitableService) ResolveWikiNode(node string) (string, error) {
	resp, err := b.client.DoRequest("GET", "/open-apis/wiki/v2/spaces/get_node?token="+url.QueryEscape(node), nil)
	if err != nil {
		return "", requestErr("知识库节点", err)
	}
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Node struct {
				ObjToken string `json:"obj_token"`
				ObjType  string `json:"obj_type"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp, &r); err != nil {
		return "", fmt.Errorf("解析知识库节点响应失败: %w", err)
	}
	if r.Code != 0 {
		return "", fmt.Errorf("知识库节点接口返回错误 [code=%d]: %s", r.Code, r.Msg)
	}
	if r.Data.Node.ObjType != "bitable" || r.Data.Node.ObjToken == "" {
		return "", fmt.Errorf("该知识库节点不是多维表格（类型：%s）", r.Data.Node.ObjType)
	}
	return r.Data.Node.ObjToken, nil
}

// readOnlyFieldTypes 公式、查找引用、创建/修改时间与人、自动编号
var readOnlyFieldTypes = map[int]bool{19: true, 20: true, 1001: true, 1002: true, 1003: true, 1004: true, 1005: true, 3001: true}

// FetchGenericFields reads the field definitions of a configured list.
func (b *BitableService) FetchGenericFields(appToken, tableID string) ([]model.ListField, error) {
	defs, err := b.listFieldDefs(appToken, tableID)
	if err != nil {
		return nil, err
	}
	fields := make([]model.ListField, 0, len(defs))
	for _, d := range defs {
		var mult *bool
		if d.Property != nil && d.Property.Multiple != nil {
			m := *d.Property.Multiple
			mult = &m
		}
		fields = append(fields, model.ListField{
			Name: d.FieldName, Type: d.Type, UIType: d.UIType, Primary: d.IsPrimary,
			ReadOnly: readOnlyFieldTypes[d.Type] || d.UIType == "Button", Multiple: mult, Options: d.optionNames(),
		})
	}
	return fields, nil
}

// CheckGenericTableAccess 轻量校验当前身份是否有权访问数据表，仅检查字段定义与首页 1 条记录，
// 不拉取全量记录分页，避免大表阻塞菜单列表加载。
func (b *BitableService) CheckGenericTableAccess(appToken, tableID, viewID string) error {
	appToken = strings.TrimSpace(appToken)
	tableID = strings.TrimSpace(tableID)
	if appToken == "" || tableID == "" {
		return fmt.Errorf("未配置多维表格数据源")
	}
	if _, err := b.listFieldDefs(appToken, tableID); err != nil {
		return err
	}
	q := url.Values{}
	q.Set("page_size", "1")
	if strings.TrimSpace(viewID) != "" {
		q.Set("view_id", strings.TrimSpace(viewID))
	}
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records", url.PathEscape(appToken), url.PathEscape(tableID))
	respBytes, err := b.client.DoRequest("GET", path+"?"+q.Encode(), nil)
	if err != nil {
		return requestErr("多维表格记录", err)
	}
	var env bitablePageEnvelope
	if err := json.Unmarshal(respBytes, &env); err != nil {
		return fmt.Errorf("解析多维表格记录响应失败: %w", err)
	}
	if env.Code != 0 {
		return fmt.Errorf("多维表格记录接口返回错误 [code=%d]: %s", env.Code, env.Msg)
	}
	return nil
}

// FetchGenericTableStream 逐页流式拉取字段定义与记录：每完成一页即回调 onPage(fields, 已累积记录快照, 是否还有下一页)，
// 便于首屏快速展示首页（>=50 条）并在后台继续补全后续分页。
func (b *BitableService) FetchGenericTableStream(appToken, tableID, viewID string, pageSize int, onPage func(fields []model.ListField, records []model.ListRecord, hasMore bool)) ([]model.ListField, []model.ListRecord, error) {
	appToken = strings.TrimSpace(appToken)
	tableID = strings.TrimSpace(tableID)
	if appToken == "" || tableID == "" {
		return nil, nil, fmt.Errorf("未配置多维表格数据源")
	}
	fields, err := b.FetchGenericFields(appToken, tableID)
	if err != nil {
		return nil, nil, err
	}
	if pageSize <= 0 || pageSize > 500 {
		pageSize = 200
	}
	q := url.Values{}
	q.Set("page_size", strconv.Itoa(pageSize))
	q.Set("automatic_fields", "true")
	if strings.TrimSpace(viewID) != "" {
		q.Set("view_id", strings.TrimSpace(viewID))
	}
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records", url.PathEscape(appToken), url.PathEscape(tableID))
	types := genericFieldTypes(fields)
	records := []model.ListRecord{}
	err = b.fetchPagesLoop(path, q, "多维表格记录", func(items json.RawMessage, hasMore bool) error {
		if len(items) > 0 {
			var page []bitableRecordItem
			if err := json.Unmarshal(items, &page); err != nil {
				return err
			}
			for _, it := range page {
				records = append(records, genericListRecord(it, types))
			}
		}
		if onPage != nil {
			onPage(fields, slices.Clone(records), hasMore)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return fields, records, nil
}

// FetchGenericTable 拉取任意数据表的字段定义与全部记录（值已格式化为展示文本）。使用当前身份。
func (b *BitableService) FetchGenericTable(appToken, tableID, viewID string) ([]model.ListField, []model.ListRecord, error) {
	_, _, fields, records, err := b.FetchGenericTableIncremental(appToken, tableID, viewID, nil)
	return fields, records, err
}

// FetchGenericTableIncremental 增量同步通用清单：
// 1. 先检查数据表 revision，与缓存一致且已有已同步缓存时直接返回 changed=false；
// 2. revision 不一致时拉取字段与记录（带 automatic_fields=true），字段未变时对 last_modified_time 未变的记录直接复用缓存。
func (b *BitableService) FetchGenericTableIncremental(appToken, tableID, viewID string, prev *model.ListCache) (int64, bool, []model.ListField, []model.ListRecord, error) {
	rev, revErr := b.FetchTableRevision(appToken, tableID)
	if revErr != nil {
		rev = 0 // 权限受限或 mock 环境未实现 /tables 时降级继续常规同步
	}
	if rev > 0 && prev != nil && prev.Revision == rev && len(prev.Fields) > 0 && !prev.LastSyncedAt.IsZero() {
		return rev, false, prev.Fields, prev.Records, nil
	}
	fields, err := b.FetchGenericFields(appToken, tableID)
	if err != nil {
		return 0, false, nil, nil, err
	}
	items, err := b.listRecords(appToken, tableID, viewID, "多维表格记录")
	if err != nil {
		return 0, false, nil, nil, err
	}
	var prevByID map[string]model.ListRecord
	sameSchema := prev != nil && listFieldsEqual(prev.Fields, fields)
	if sameSchema && len(prev.Records) > 0 {
		prevByID = make(map[string]model.ListRecord, len(prev.Records))
		for _, r := range prev.Records {
			prevByID[r.RecordID] = r
		}
	}
	records := make([]model.ListRecord, 0, len(items))
	types := genericFieldTypes(fields)
	recordsChanged := !sameSchema || prev == nil || len(items) != len(prev.Records)
	for i, item := range items {
		if sameSchema {
			if old, ok := prevByID[item.RecordID]; ok && item.LastModifiedTime > 0 && old.LastModifiedTime == item.LastModifiedTime && !needsPersonIDRefresh(old, types) {
				if !recordsChanged && i < len(prev.Records) && prev.Records[i].RecordID != item.RecordID {
					recordsChanged = true
				}
				records = append(records, old)
				continue
			}
		}
		recordsChanged = true
		records = append(records, genericListRecord(item, types))
	}
	changed := recordsChanged || prev == nil || prev.LastSyncedAt.IsZero()
	return rev, changed, fields, records, nil
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func needsPersonIDRefresh(rec model.ListRecord, types map[string]int) bool {
	for k, typ := range types {
		if typ == 11 && strings.TrimSpace(rec.Fields[k]) != "" && len(rec.UserIDs[k]) == 0 {
			return true
		}
	}
	return false
}

func listFieldsEqual(a, b []model.ListField) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Type != b[i].Type || a[i].UIType != b[i].UIType ||
			a[i].Primary != b[i].Primary || a[i].ReadOnly != b[i].ReadOnly ||
			!boolPtrEqual(a[i].Multiple, b[i].Multiple) ||
			len(a[i].Options) != len(b[i].Options) {
			return false
		}
		for j := range a[i].Options {
			if a[i].Options[j] != b[i].Options[j] {
				return false
			}
		}
	}
	return true
}

// CreateGenericRecord writes one record to the selected table and returns its current values.
func (b *BitableService) CreateGenericRecord(appToken, tableID, clientToken string, fields []model.ListField, values map[string]any) (model.ListRecord, error) {
	tableID, err := b.resolveTableID(appToken, tableID)
	if err != nil {
		return model.ListRecord{}, err
	}
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records?client_token=%s",
		url.PathEscape(appToken), url.PathEscape(tableID), url.QueryEscape(clientToken))
	raw, err := b.client.DoRequest("POST", path, map[string]any{"fields": values})
	if err != nil {
		return model.ListRecord{}, requestErr("新增多维表格记录", err)
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Record bitableRecordItem `json:"record"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return model.ListRecord{}, fmt.Errorf("解析新增记录响应失败: %w", err)
	}
	if out.Code != 0 || out.Data.Record.RecordID == "" {
		return model.ListRecord{}, fmt.Errorf("新增多维表格记录失败 [code=%d]: %s", out.Code, out.Msg)
	}
	return genericListRecord(out.Data.Record, genericFieldTypes(fields)), nil
}

func genericFieldTypes(fields []model.ListField) map[string]int {
	types := make(map[string]int, len(fields))
	for _, field := range fields {
		types[field.Name] = field.Type
		if field.UIType == "Button" {
			types[field.Name] = 3001
		} else if field.UIType == "User" && field.Type == 0 {
			types[field.Name] = 11
		}
	}
	return types
}

// cellUserIDs 人员字段值里的 open_id：[{"id":"ou_...","name":"..."}] 或 {"value":[...]}
func cellUserIDs(v interface{}) []string {
	switch val := v.(type) {
	case map[string]interface{}:
		if inner, ok := val["value"]; ok {
			return cellUserIDs(inner)
		}
		if id, _ := val["id"].(string); strings.TrimSpace(id) != "" {
			return []string{strings.TrimSpace(id)}
		}
	case []interface{}:
		var out []string
		for _, it := range val {
			if m, ok := it.(map[string]interface{}); ok {
				if id, _ := m["id"].(string); strings.TrimSpace(id) != "" {
					out = append(out, strings.TrimSpace(id))
				}
			}
		}
		return out
	}
	return nil
}

// cellLinkIDs 关联字段值里的 record_id：{link_record_ids:[…]} 或 [{record_ids:[…]}…]
func cellLinkIDs(v interface{}) []string {
	switch val := v.(type) {
	case map[string]interface{}:
		return stringList(val["link_record_ids"])
	case []interface{}:
		var out []string
		for _, it := range val {
			if m, ok := it.(map[string]interface{}); ok {
				out = append(out, stringList(m["record_ids"])...)
				out = append(out, stringList(m["link_record_ids"])...)
			}
		}
		return out
	}
	return nil
}

func genericListRecord(it bitableRecordItem, types map[string]int) model.ListRecord {
	rec := model.ListRecord{RecordID: it.RecordID, LastModifiedTime: it.LastModifiedTime, Fields: map[string]string{}}
	for k, v := range it.Fields {
		if types[k] != 3001 {
			if s := FormatCellValue(v, types[k]); s != "" {
				rec.Fields[k] = s
			}
		}
		switch types[k] {
		case 11: // 人员：保存对应的 open_id 列表，供编辑人员字段回写
			if ids := cellUserIDs(v); len(ids) > 0 {
				if rec.UserIDs == nil {
					rec.UserIDs = map[string][]string{}
				}
				rec.UserIDs[k] = ids
			}
		case 15, 3001: // 只有接口明确返回链接时，才在页面上直接打开
			link := cellHyperlink(v)
			if types[k] == 3001 {
				link = buttonCellLink(v)
			}
			if link != "" {
				if rec.Links == nil {
					rec.Links = map[string]string{}
				}
				rec.Links[k] = link
			}
		case 18, 21: // 单向 / 双向关联：记下被关联 record_id，供父子关联字段树形显示
			if ids := cellLinkIDs(v); len(ids) > 0 {
				if rec.LinkIDs == nil {
					rec.LinkIDs = map[string][]string{}
				}
				rec.LinkIDs[k] = ids
			}
		case 17: // 附件：页面按扩展名把图片渲染成缩略图
			if imgs := cellImages(v); len(imgs) > 0 {
				if rec.Images == nil {
					rec.Images = map[string][]model.ListImage{}
				}
				rec.Images[k] = imgs
			}
		}
	}
	return rec
}

// A button value can expose a resolved URL. An automation/action configuration
// without an explicit URL is left to Feishu so its configured effects still run.
func buttonCellLink(value any) string {
	switch v := value.(type) {
	case map[string]any:
		action, _ := v["action"].(string)
		if action != "" && action != "open_url" && action != "open_link" {
			return ""
		}
		for _, key := range []string{"link", "url"} {
			if raw, ok := v[key].(string); ok && isHTTPURL(raw) {
				return strings.TrimSpace(raw)
			}
		}
		return buttonCellLink(v["value"])
	case []any:
		if len(v) == 1 {
			return buttonCellLink(v[0])
		}
	}
	return ""
}

func (b *BitableService) RecordShareURL(appToken, tableID, recordID string) (string, error) {
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records/batch_get",
		url.PathEscape(appToken), url.PathEscape(tableID))
	body := map[string]any{"record_ids": []string{recordID}, "with_shared_url": true}
	raw, err := b.client.DoUserRequest("POST", path, body)
	if err != nil {
		return "", requestErr("飞书记录链接", err)
	}
	var response struct {
		Code int `json:"code"`
		Data struct {
			Records []struct {
				RecordID string `json:"record_id"`
				URL      string `json:"shared_url"`
			} `json:"records"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", err
	}
	for _, record := range response.Data.Records {
		if response.Code == 0 && record.RecordID == recordID && IsFeishuRecordURL(record.URL) {
			return record.URL, nil
		}
	}
	return "", fmt.Errorf("飞书未返回可访问的记录链接（错误码 %d）", response.Code)
}

func IsFeishuRecordURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !strings.HasPrefix(u.Path, "/record/") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "feishu.cn" || strings.HasSuffix(host, ".feishu.cn") ||
		host == "larksuite.com" || strings.HasSuffix(host, ".larksuite.com")
}

// cellHyperlink 取超链接字段的地址：正常值是 {link,text}；公式/查找引用外层还有 {type,value}。
func cellHyperlink(v interface{}) string {
	switch x := v.(type) {
	case map[string]interface{}:
		if inner, ok := x["value"]; ok {
			return cellHyperlink(inner)
		}
		if s, ok := x["link"].(string); ok && isHTTPURL(s) {
			return strings.TrimSpace(s)
		}
		if s, ok := x["text"].(string); ok && isHTTPURL(s) {
			return strings.TrimSpace(s)
		}
	case []interface{}:
		if len(x) == 1 {
			return cellHyperlink(x[0])
		}
	}
	return ""
}

// cellImages 取附件字段里的图片（只保留能直接展示的 http(s) 地址）；非图片附件由文本列展示文件名。
func cellImages(v interface{}) []model.ListImage {
	arr, ok := v.([]interface{})
	if !ok {
		return nil
	}
	var out []model.ListImage
	for _, it := range arr {
		m, ok := it.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		if !looksLikeImage(name, m["type"]) {
			continue
		}
		link, _ := m["url"].(string)
		if !isHTTPURL(link) {
			link, _ = m["tmp_url"].(string)
		}
		if !isHTTPURL(link) {
			continue
		}
		out = append(out, model.ListImage{Name: name, URL: strings.TrimSpace(link)})
	}
	return out
}

var imageExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true, ".svg": true}

// looksLikeImage 附件是否图片：优先看扩展名，其次看飞书给的 type。
func looksLikeImage(name string, typ interface{}) bool {
	if i := strings.LastIndex(name, "."); i >= 0 {
		if imageExts[strings.ToLower(name[i:])] {
			return true
		}
	}
	if s, ok := typ.(string); ok {
		return strings.EqualFold(s, "image")
	}
	return false
}

func isHTTPURL(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// FormatCellValue 把多维表格单元格原始值转成展示文本：人员取姓名、附件取文件名、关联取文本、日期按东八区格式化、
// 复选框为 是/否、多值以「、」连接；公式/查找引用 {type,value} 递归取 value。
func FormatCellValue(v interface{}, fieldType int) string {
	if v == nil {
		return ""
	}
	switch fieldType {
	case 19, 20: // 查找引用 / 公式
		if wrapper, ok := v.(map[string]any); ok {
			if fieldType, ok := wrapper["type"].(float64); ok && (fieldType == 5 || fieldType == 1001 || fieldType == 1002) {
				return extractDate(wrapper["value"])
			}
		}
		text, _ := firstCellValue(v, func(item any) (string, bool) {
			parts := cellParts(item)
			if len(parts) == 0 {
				return "", false
			}
			return parts[0], true
		})
		return text
	case 5, 1001, 1002: // 日期 / 创建时间 / 修改时间
		if f, ok := v.(float64); ok {
			t := time.UnixMilli(int64(f)).In(cstZone)
			if t.Hour() == 0 && t.Minute() == 0 {
				return t.Format("2006-01-02")
			}
			return t.Format("2006-01-02 15:04")
		}
	case 7:
		if b, ok := v.(bool); ok {
			if b {
				return "是"
			}
			return "否"
		}
	}
	return strings.Join(cellParts(v), "、")
}

func cellParts(v interface{}) []string {
	switch val := v.(type) {
	case nil:
		return nil
	case string:
		if s := strings.TrimSpace(val); s != "" {
			return []string{s}
		}
		return nil
	case float64:
		return []string{strconv.FormatFloat(val, 'f', -1, 64)}
	case bool:
		if val {
			return []string{"是"}
		}
		return []string{"否"}
	case []interface{}:
		// 富文本片段数组：直接拼接为一段文字
		if isTextSegments(val) {
			var sb strings.Builder
			for _, it := range val {
				m := it.(map[string]interface{})
				t, _ := m["text"].(string)
				sb.WriteString(t)
			}
			if s := strings.TrimSpace(sb.String()); s != "" {
				return []string{s}
			}
			return nil
		}
		var out []string
		for _, it := range val {
			out = append(out, cellParts(it)...)
		}
		return out
	case map[string]interface{}:
		if inner, ok := val["value"]; ok { // 公式 / 查找引用
			return cellParts(inner)
		}
		for _, k := range []string{"name", "en_name", "full_address"} { // 人员 / 附件 / 群 / 地理位置
			if s, ok := val[k].(string); ok && strings.TrimSpace(s) != "" {
				return []string{strings.TrimSpace(s)}
			}
		}
		if arr := stringList(val["text_arr"]); len(arr) > 0 { // 关联
			return arr
		}
		if s, ok := val["text"].(string); ok && strings.TrimSpace(s) != "" { // 超链接 / 关联
			return []string{strings.TrimSpace(s)}
		}
		if s, ok := val["link"].(string); ok && s != "" {
			return []string{s}
		}
		if ids := stringList(val["link_record_ids"]); len(ids) > 0 {
			return ids
		}
		return nil
	}
	return []string{fmt.Sprintf("%v", v)}
}

// isTextSegments 是否为富文本片段数组（[{type:text,text:…}]，不含人员/附件等带 name 的对象）
func isTextSegments(arr []interface{}) bool {
	if len(arr) == 0 {
		return false
	}
	for _, it := range arr {
		m, ok := it.(map[string]interface{})
		if !ok {
			return false
		}
		if _, ok := m["text"].(string); !ok {
			return false
		}
		if _, has := m["name"]; has {
			return false
		}
		if _, has := m["record_ids"]; has {
			return false
		}
		if _, has := m["text_arr"]; has {
			return false
		}
		if typ, _ := m["type"].(string); typ != "" && typ != "text" && typ != "url" && typ != "mention" {
			return false
		}
	}
	return true
}
