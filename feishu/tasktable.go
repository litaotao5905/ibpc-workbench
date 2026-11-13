package feishu

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"ibpc-workbench/config"
)

// ErrTaskTableNotFound 多维表格里没有「开发任务」表（或缺少必需字段），会话 ↔ 开发项同步整块关闭
var ErrTaskTableNotFound = errors.New("未找到「开发任务」表")

// taskTableBatchSize 多维表格批量新增 / 更新每次最多 500 条
const taskTableBatchSize = 500

// TaskTableRow 「开发任务」表的一行（一行 = 一个工作台会话）
type TaskTableRow struct {
	RecordID string
	ConvID   string
	Title    string
	Creator  string
	Links    []string // 关联开发项（开发清单 record_id，按表格顺序）
}

// TaskTableWrite 要写入「开发任务」表的一行。RecordID 为空=新建。Creator 为空时不写该字段。
type TaskTableWrite struct {
	RecordID string
	ConvID   string
	Title    string
	Creator  string
	Links    []string
}

// ResolveTaskTable 解析「开发任务」表的 table_id，并确认必需字段（会话ID、关联开发项）存在。
// 表或字段不存在时返回 ErrTaskTableNotFound（包装了原因）。
func (b *BitableService) ResolveTaskTable(tc config.TaskTableConfig) (string, error) {
	tc = tc.WithDefaults()
	appToken := b.cfg.Snapshot().Bitable.AppToken
	if appToken == "" {
		return "", fmt.Errorf("%w：多维表格 app_token 未配置", ErrTaskTableNotFound)
	}
	tableID := tc.TableID
	if tableID == "" {
		cacheKey := appToken + "\x00tasktable\x00" + tc.TableName
		b.tableMu.Lock()
		tableID = b.tableCache[cacheKey]
		b.tableMu.Unlock()
		if tableID == "" {
			tables, err := b.listTables(appToken)
			if err != nil {
				return "", err
			}
			for _, t := range tables {
				if t.Name == tc.TableName {
					tableID = t.TableID
					break
				}
			}
			if tableID == "" {
				return "", fmt.Errorf("%w：多维表格中没有名为「%s」的数据表（本次使用身份：%s）", ErrTaskTableNotFound, tc.TableName, b.identityLabel())
			}
			b.tableMu.Lock()
			if b.tableCache == nil {
				b.tableCache = make(map[string]string)
			}
			b.tableCache[cacheKey] = tableID
			b.tableMu.Unlock()
		}
	}
	defs, err := b.listFieldDefs(appToken, tableID)
	if err != nil {
		return "", err
	}
	have := map[string]bool{}
	for _, d := range defs {
		have[d.FieldName] = true
	}
	for _, f := range []string{tc.ConvIDField, tc.LinksField} {
		if !have[f] {
			return "", fmt.Errorf("%w：「%s」表缺少字段【%s】", ErrTaskTableNotFound, tc.TableName, f)
		}
	}
	return tableID, nil
}

// ListTaskTableRows 拉取「开发任务」表全部行
func (b *BitableService) ListTaskTableRows(tableID string, tc config.TaskTableConfig) ([]TaskTableRow, error) {
	tc = tc.WithDefaults()
	records, err := b.listRecords(b.cfg.Snapshot().Bitable.AppToken, tableID, "", "开发任务表记录")
	if err != nil {
		return nil, err
	}
	rows := make([]TaskTableRow, 0, len(records))
	for _, r := range records {
		rows = append(rows, TaskTableRow{
			RecordID: r.RecordID,
			ConvID:   strings.TrimSpace(plainText(r.Fields[tc.ConvIDField])),
			Title:    strings.TrimSpace(plainText(r.Fields[tc.TitleField])),
			Creator:  strings.TrimSpace(plainText(r.Fields[tc.CreatorField])),
			Links:    extractLinkRecordIDs(r.Fields[tc.LinksField]),
		})
	}
	return rows, nil
}

func taskTableFields(tc config.TaskTableConfig, w TaskTableWrite) map[string]interface{} {
	fields := map[string]interface{}{
		tc.TitleField:  w.Title,
		tc.ConvIDField: w.ConvID,
	}
	if len(w.Links) > 0 {
		fields[tc.LinksField] = append([]string(nil), w.Links...)
	} else {
		fields[tc.LinksField] = nil // 清空关联
	}
	if strings.TrimSpace(w.Creator) != "" {
		fields[tc.CreatorField] = w.Creator
	}
	return fields
}

type batchRecordsResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		Records []struct {
			RecordID string `json:"record_id"`
		} `json:"records"`
	} `json:"data"`
}

func (b *BitableService) postRecordsBatch(tableID, action string, records []map[string]interface{}) (*batchRecordsResp, error) {
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records/%s", url.PathEscape(b.cfg.Snapshot().Bitable.AppToken), url.PathEscape(tableID), action)
	respBytes, err := b.client.DoRequest("POST", path, map[string]interface{}{"records": records})
	if err != nil {
		return nil, fmt.Errorf("写入开发任务表失败: %w", err)
	}
	var resp batchRecordsResp
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return nil, fmt.Errorf("解析开发任务表写入响应失败: %w", err)
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("开发任务表写入错误 [code=%d]: %s", resp.Code, resp.Msg)
	}
	return &resp, nil
}

// CreateTaskTableRows 批量新增行（每批最多 500 条）。返回与入参一一对应的新 record_id；
// 某一批失败时，该批及之后的位置为空串，并返回第一个错误。
func (b *BitableService) CreateTaskTableRows(tableID string, tc config.TaskTableConfig, rows []TaskTableWrite) ([]string, error) {
	tc = tc.WithDefaults()
	ids := make([]string, len(rows))
	for start := 0; start < len(rows); start += taskTableBatchSize {
		end := min(start+taskTableBatchSize, len(rows))
		records := make([]map[string]interface{}, 0, end-start)
		for _, w := range rows[start:end] {
			records = append(records, map[string]interface{}{"fields": taskTableFields(tc, w)})
		}
		resp, err := b.postRecordsBatch(tableID, "batch_create", records)
		if err != nil {
			return ids, err
		}
		if len(resp.Data.Records) != end-start {
			return ids, fmt.Errorf("开发任务表新增返回 %d 条，应为 %d 条", len(resp.Data.Records), end-start)
		}
		for i, r := range resp.Data.Records {
			ids[start+i] = r.RecordID
		}
	}
	return ids, nil
}

// UpdateTaskTableRows 批量更新行（每批最多 500 条）。返回每行是否写入成功（按入参顺序）与第一个错误。
func (b *BitableService) UpdateTaskTableRows(tableID string, tc config.TaskTableConfig, rows []TaskTableWrite) ([]bool, error) {
	tc = tc.WithDefaults()
	ok := make([]bool, len(rows))
	var firstErr error
	for start := 0; start < len(rows); start += taskTableBatchSize {
		end := min(start+taskTableBatchSize, len(rows))
		records := make([]map[string]interface{}, 0, end-start)
		for _, w := range rows[start:end] {
			records = append(records, map[string]interface{}{"record_id": w.RecordID, "fields": taskTableFields(tc, w)})
		}
		if _, err := b.postRecordsBatch(tableID, "batch_update", records); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for i := start; i < end; i++ {
			ok[i] = true
		}
	}
	return ok, firstErr
}

// extractLinkRecordIDs 从关联字段取全部被关联记录的 record_id（去重，保持顺序）。格式兼容见 extractLinkRecordID。
func extractLinkRecordIDs(v interface{}) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	var walk func(v interface{})
	walk = func(v interface{}) {
		switch x := v.(type) {
		case string:
			add(x)
		case []string:
			for _, s := range x {
				add(s)
			}
		case []interface{}:
			for _, it := range x {
				walk(it)
			}
		case map[string]interface{}:
			found := false
			for _, k := range []string{"link_record_ids", "record_ids"} {
				for _, id := range stringList(x[k]) {
					add(id)
					found = true
				}
			}
			if found {
				return
			}
			for _, k := range []string{"record_id", "id"} {
				if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
					add(s)
					return
				}
			}
		}
	}
	walk(v)
	return out
}

// plainText 文本字段取纯文本：多段富文本直接拼接（不加空格），其余同 extractString
func plainText(v interface{}) string {
	arr, ok := v.([]interface{})
	if !ok {
		return extractString(v)
	}
	var sb strings.Builder
	for _, item := range arr {
		switch x := item.(type) {
		case string:
			sb.WriteString(x)
		case map[string]interface{}:
			if text, ok := x["text"].(string); ok {
				sb.WriteString(text)
			}
		}
	}
	return sb.String()
}
