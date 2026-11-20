package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"ibpc-workbench/model"
)

const (
	structuredMaxLists = 3
	structuredMaxRows  = 20
	structuredMaxField = 200

	metricDevelopedNotAccepted = "developed_not_accepted"
	metricClosedIssue          = "closed_issue"

	coverageAuthorizedComplete = "complete_for_authorized_sources"
	coverageAuthorizedPartial  = "partial"
)

var (
	ErrQueryInvalid = errors.New("结构化查询参数无效")
	ErrQueryDenied  = errors.New("无权访问当前来源或项目")
)

type StructuredQueryInput struct {
	Question string            `json:"question"`
	ListID   string            `json:"list_id"`
	Filters  map[string]string `json:"filters"`
	GroupBy  string            `json:"group_by"`
	Metric   string            `json:"metric"`
	Limit    int               `json:"limit"`
}

type StructuredGroup struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

type StructuredRow struct {
	ListID   string            `json:"list_id"`
	ListName string            `json:"list_name"`
	RecordID string            `json:"record_id"`
	Fields   map[string]string `json:"fields"`
}

type StructuredSourceRef struct {
	Type     string `json:"type"`
	ListID   string `json:"list_id"`
	RecordID string `json:"record_id"`
}

type QueryFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type StructuredQueryResult struct {
	QueryType        string                `json:"query_type"`
	Scope            string                `json:"scope"`
	Metric           string                `json:"metric,omitempty"`
	MetricDefinition string                `json:"metric_definition,omitempty"`
	Total            int                   `json:"total"`
	GroupBy          string                `json:"group_by,omitempty"`
	Groups           []StructuredGroup     `json:"groups"`
	Rows             []StructuredRow       `json:"rows"`
	SourceRefs       []StructuredSourceRef `json:"source_refs"`
	Coverage         string                `json:"coverage"`
	Failure          *QueryFailure         `json:"failure,omitempty"`
	Note             string                `json:"note,omitempty"`
}

type KnowledgeSourceStatus struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

func QueryErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrViewerAuthRequired):
		return QueryAuthInvalid
	case errors.Is(err, ErrViewerDataUnavailable), errors.Is(err, ErrViewerSyncBusy):
		return QuerySourcesUnverified
	case errors.Is(err, ErrQueryDenied):
		return QueryAccessDenied
	case errors.Is(err, ErrListNotFound):
		return QueryNotFound
	default:
		return ""
	}
}

func (s *WorkbenchService) KnowledgeSources(openID string) ([]KnowledgeSourceStatus, error) {
	if strings.TrimSpace(openID) == "" {
		return nil, ErrViewerAuthRequired
	}
	defs, err := s.VisibleListDefs(openID, false)
	if err != nil {
		return nil, err
	}
	out := make([]KnowledgeSourceStatus, 0, len(defs))
	for _, def := range defs {
		status := "bound"
		if strings.TrimSpace(def.AppToken) == "" || strings.TrimSpace(def.TableID) == "" {
			status = "unconfigured"
		}
		if cache := s.store.GetListCache(def.ID); cache != nil && cache.Partial {
			status = "partial"
		}
		out = append(out, KnowledgeSourceStatus{ID: def.ID, Name: def.Name, Type: "list", Status: status})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *WorkbenchService) StructuredQuery(ctx context.Context, openID string, in StructuredQueryInput) (StructuredQueryResult, error) {
	if err := ctx.Err(); err != nil {
		return StructuredQueryResult{}, err
	}
	if strings.TrimSpace(openID) == "" {
		return StructuredQueryResult{}, ErrViewerAuthRequired
	}
	if len(in.Question) > 512 || len(in.Filters) > 8 || (in.Limit != 0 && (in.Limit < 0 || in.Limit > structuredMaxRows)) {
		return StructuredQueryResult{}, ErrQueryInvalid
	}
	limit := in.Limit
	if limit == 0 {
		limit = structuredMaxRows
	}
	plan := PlanQuery(in.Question)
	metric := strings.TrimSpace(in.Metric)
	if metric == "" {
		metric = plan.Metric
	}
	if metric != "" && metric != metricDevelopedNotAccepted && metric != metricClosedIssue {
		return StructuredQueryResult{}, ErrQueryInvalid
	}
	result := StructuredQueryResult{
		QueryType: "task_summary", Scope: "current_project", Metric: metric,
		MetricDefinition: metricDefinition(metric), Coverage: coverageAuthorizedComplete,
		Groups: []StructuredGroup{}, Rows: []StructuredRow{}, SourceRefs: []StructuredSourceRef{},
		GroupBy: strings.TrimSpace(in.GroupBy),
	}
	defs, err := s.VisibleListDefs(openID, false)
	if err != nil {
		return StructuredQueryResult{}, err
	}
	selected, err := selectStructuredLists(defs, s.GetListDef(in.ListID), strings.TrimSpace(in.ListID), in.Question)
	if err != nil {
		return StructuredQueryResult{}, err
	}
	if len(selected) == 0 {
		result.Failure = &QueryFailure{Code: QueryNotFound, Message: "在已授权且已检索的清单中未找到可查询的来源"}
		result.Coverage = coverageAuthorizedComplete
		return result, nil
	}
	if len(defs) > len(selected) && strings.TrimSpace(in.ListID) == "" && !questionHintsList(in.Question) {
		result.Coverage = coverageAuthorizedPartial
		result.Note = "未指定清单时只查询了前 3 个已授权清单"
	}

	type hit struct {
		def    *model.ListDef
		record model.ListRecord
		fields map[string]string
	}
	var hits []hit
	skipped := 0
	for _, def := range selected {
		if err := ctx.Err(); err != nil {
			return StructuredQueryResult{}, err
		}
		cache, err := s.ListDataForViewer(def.ID, openID, false, false)
		if err != nil {
			return StructuredQueryResult{}, err
		}
		if cache == nil {
			return StructuredQueryResult{}, ErrViewerDataUnavailable
		}
		if cache.Partial {
			result.Coverage = coverageAuthorizedPartial
			result.Note = joinNote(result.Note, "结果只覆盖当前账号已授权且已同步的记录，不能当成全部项目历史")
		}
		matched, fields, note, ambiguous := filterStructuredRecords(cache, metric, in.Filters, result.GroupBy)
		if ambiguous {
			result.Total = 0
			result.Rows = []StructuredRow{}
			result.Groups = []StructuredGroup{}
			result.SourceRefs = []StructuredSourceRef{}
			result.Coverage = coverageAuthorizedPartial
			result.Failure = &QueryFailure{Code: QueryKnowledgeCoverage, Message: note}
			result.Note = note
			return result, nil
		}
		if note != "" {
			skipped++
			result.Note = joinNote(result.Note, note)
			result.Coverage = coverageAuthorizedPartial
			continue
		}
		keep := map[string]bool{}
		for _, name := range fields {
			keep[name] = true
		}
		for _, record := range matched {
			hits = append(hits, hit{def: def, record: record, fields: projectFields(record.Fields, keep)})
		}
	}
	if skipped == len(selected) && metric != "" {
		result.Failure = &QueryFailure{Code: QueryKnowledgeCoverage, Message: "清单缺少该统计口径所需的字段，已停止汇总"}
		result.Note = result.Failure.Message
		return result, nil
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].def.ID == hits[j].def.ID {
			return hits[i].record.RecordID < hits[j].record.RecordID
		}
		return hits[i].def.ID < hits[j].def.ID
	})
	result.Total = len(hits)
	if result.GroupBy != "" {
		counts := map[string]int{}
		for _, item := range hits {
			value := strings.TrimSpace(item.record.Fields[result.GroupBy])
			if value == "" {
				value = "未填写"
			}
			counts[value]++
		}
		for value, count := range counts {
			result.Groups = append(result.Groups, StructuredGroup{Value: truncateRunes(value, structuredMaxField), Count: count})
		}
		sort.Slice(result.Groups, func(i, j int) bool {
			if result.Groups[i].Count == result.Groups[j].Count {
				return result.Groups[i].Value < result.Groups[j].Value
			}
			return result.Groups[i].Count > result.Groups[j].Count
		})
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	for _, item := range hits {
		result.Rows = append(result.Rows, StructuredRow{
			ListID: item.def.ID, ListName: item.def.Name, RecordID: item.record.RecordID, Fields: item.fields,
		})
		result.SourceRefs = append(result.SourceRefs, StructuredSourceRef{Type: "feishu_bitable", ListID: item.def.ID, RecordID: item.record.RecordID})
	}
	if result.Total == 0 && result.Failure == nil {
		result.Failure = &QueryFailure{Code: QueryNotFound, Message: "在已授权且已检索的清单中未找到匹配记录"}
	}
	return result, nil
}

func selectStructuredLists(visible []*model.ListDef, requested *model.ListDef, listID, question string) ([]*model.ListDef, error) {
	allowed := make(map[string]*model.ListDef, len(visible))
	ordered := make([]*model.ListDef, 0, len(visible))
	for _, def := range visible {
		if def == nil || def.ID == "" {
			continue
		}
		if _, ok := allowed[def.ID]; ok {
			continue
		}
		allowed[def.ID] = def
		ordered = append(ordered, def)
	}
	if listID != "" {
		if requested == nil {
			return nil, ErrListNotFound
		}
		if allowed[listID] == nil {
			return nil, ErrQueryDenied
		}
		return []*model.ListDef{allowed[listID]}, nil
	}
	if questionHintsList(question) {
		var matched []*model.ListDef
		for _, def := range ordered {
			if listNameMatches(def.Name, question) {
				matched = append(matched, def)
			}
		}
		if len(matched) > structuredMaxLists {
			return matched[:structuredMaxLists], nil
		}
		return matched, nil
	}
	if len(ordered) > structuredMaxLists {
		return ordered[:structuredMaxLists], nil
	}
	return ordered, nil
}

func questionHintsList(question string) bool {
	return containsAny(question, "问题", "开发", "验收")
}

func listNameMatches(name, question string) bool {
	switch {
	case strings.Contains(question, "问题") && strings.Contains(name, "问题"):
		return true
	case strings.Contains(question, "开发") && strings.Contains(name, "开发"):
		return true
	case strings.Contains(question, "验收") && strings.Contains(name, "验收"):
		return true
	default:
		return false
	}
}

func filterStructuredRecords(cache *model.ListCache, metric string, filters map[string]string, groupBy string) ([]model.ListRecord, []string, string, bool) {
	if cache == nil {
		return nil, nil, "", false
	}
	names := map[string]bool{}
	for _, field := range cache.Fields {
		names[field.Name] = true
	}
	for name := range filters {
		if !names[name] {
			return nil, nil, "清单中没有字段「" + name + "」，无法按该条件筛选", true
		}
	}
	if groupBy != "" && !names[groupBy] {
		return nil, nil, "清单中没有字段「" + groupBy + "」，无法按该字段汇总", true
	}
	devName := firstField(names, "开发状态", "完成状态", "开发进度")
	acceptName := firstField(names, "验收状态", "验收结果")
	statusName := firstField(names, "状态", "问题状态")
	used := []string{}
	for _, name := range []string{devName, acceptName, statusName, groupBy} {
		if name != "" {
			used = append(used, name)
		}
	}
	for name := range filters {
		used = append(used, name)
	}
	if metric == metricDevelopedNotAccepted && devName == "" && acceptName == "" && statusName == "" {
		return nil, nil, "清单缺少开发状态或验收状态，无法判断开发完成与验收完成的差异", false
	}
	if metric == metricClosedIssue && statusName == "" {
		return nil, nil, "清单缺少问题状态，无法判断问题是否关闭", false
	}
	ambiguous := false
	note := ""
	if metric == metricDevelopedNotAccepted && devName == "" && acceptName == "" {
		hasDev, hasAccept := false, false
		for _, record := range cache.Records {
			value := record.Fields[statusName]
			hasDev = hasDev || fieldHas(value, "开发完成", "已开发", "已合并", "已完成")
			hasAccept = hasAccept || fieldHas(value, "已验收", "验收通过", "验收完成", "测试通过")
		}
		if !hasDev || !hasAccept {
			ambiguous = true
			note = "无法判断“完成”指代码合并还是测试通过，两者需要分开的状态字段或可区分的状态值"
		}
	}
	if ambiguous {
		return nil, used, note, true
	}
	var matched []model.ListRecord
	for _, record := range cache.Records {
		if !filtersMatch(record.Fields, filters) {
			continue
		}
		if !metricMatch(metric, record.Fields, devName, acceptName, statusName) {
			continue
		}
		matched = append(matched, record)
	}
	return matched, used, "", false
}

func metricMatch(metric string, fields map[string]string, devName, acceptName, statusName string) bool {
	switch metric {
	case "":
		return true
	case metricDevelopedNotAccepted:
		if devName != "" || acceptName != "" {
			return fieldHas(fields[devName], "开发完成", "已开发", "已合并", "已完成") &&
				!fieldHas(fields[acceptName], "已验收", "验收通过", "验收完成", "测试通过")
		}
		value := fields[statusName]
		return fieldHas(value, "开发完成", "已开发", "已合并", "已完成") &&
			!fieldHas(value, "已验收", "验收通过", "验收完成", "测试通过")
	case metricClosedIssue:
		return fieldHas(fields[statusName], "已关闭", "已解决")
	default:
		return false
	}
}

func filtersMatch(fields map[string]string, filters map[string]string) bool {
	for name, want := range filters {
		if strings.TrimSpace(fields[name]) != strings.TrimSpace(want) {
			return false
		}
	}
	return true
}

func firstField(names map[string]bool, candidates ...string) string {
	for _, name := range candidates {
		if names[name] {
			return name
		}
	}
	return ""
}

func fieldHas(value string, words ...string) bool {
	value = strings.TrimSpace(value)
	for _, word := range words {
		if word != "" && strings.Contains(value, word) {
			return true
		}
	}
	return false
}

func projectFields(fields map[string]string, keep map[string]bool) map[string]string {
	out := make(map[string]string, len(keep))
	for name := range keep {
		if name == "" {
			continue
		}
		out[name] = truncateRunes(strings.TrimSpace(fields[name]), structuredMaxField)
	}
	return out
}

func metricDefinition(metric string) string {
	switch metric {
	case metricDevelopedNotAccepted:
		return "开发完成且未验收：开发状态属于开发完成、已开发、已合并或已完成，且验收状态不属于已验收、验收通过、验收完成或测试通过"
	case metricClosedIssue:
		return "问题关闭：问题状态属于已关闭或已解决，不代表已经验收通过"
	default:
		return ""
	}
}

func joinNote(current, next string) string {
	current, next = strings.TrimSpace(current), strings.TrimSpace(next)
	if current == "" {
		return next
	}
	if next == "" || strings.Contains(current, next) {
		return current
	}
	return current + "；" + next
}

func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}
