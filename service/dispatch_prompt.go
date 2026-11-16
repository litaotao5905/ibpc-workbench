package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"time"

	"ibpc-workbench/model"
)

const (
	dispatchDraftTimeout   = 15 * time.Second
	dispatchTitleMaxRunes  = 20
)

// DispatchPromptDraftResult AI 生成/润色发起会话自然语言提示词的结果
type DispatchPromptDraftResult struct {
	Title          string `json:"title,omitempty"`
	Prompt         string `json:"prompt"`
	AIUsed         bool   `json:"ai_used"`
	FallbackReason string `json:"fallback_reason,omitempty"`
	ItemCount      int    `json:"item_count"`
}

// BuildLocalSnapshots 从本地清单缓存构造关联条目快照（仅用于 mock / 离线模式或内部调用）
func (s *WorkbenchService) BuildLocalSnapshots(items []model.SourceItem) []model.SnapshotItem {
	items = model.NormalizeSourceItems(items)
	if len(items) == 0 {
		return nil
	}
	out := make([]model.SnapshotItem, 0, len(items))
	for _, it := range items {
		def := s.store.GetListDef(it.ListID)
		if def == nil {
			continue
		}
		cache, _, _ := s.ListData(def.ID)
		var rec *model.ListRecord
		seq := 0
		if cache != nil {
			for n := range cache.Records {
				if cache.Records[n].RecordID == it.RecordID {
					rec = &cache.Records[n]
					seq = n + 1
					break
				}
			}
		}
		if rec == nil {
			out = append(out, model.SnapshotItem{
				ListID:   def.ID,
				ListName: def.Name,
				AppToken: def.AppToken,
				TableID:  def.TableID,
				RecordID: it.RecordID,
				Title:    it.Title,
			})
			continue
		}
		tf := listTitleField(def, cache.Fields)
		title := strings.TrimSpace(rec.Fields[tf])
		if title == "" {
			title = strings.TrimSpace(it.Title)
		}
		if title == "" {
			title = fmt.Sprintf("%s #%d", def.Name, seq)
		}
		out = append(out, buildScopedSnapshotItem(def, rec, seq, title, nil, s.devCodeFromFields(def, rec.Fields, nil)))
	}
	return out
}

// BuildDispatchPromptDraft 根据当前用户有权看到的条目快照（及可选手写补充、项目背景）生成简短标题（≤20字）与第一人称自然交互消息。
// 禁用思考模式以防推理模型消耗完输出 token；若未配置 AI 或调用超时/失败，降级为无结构化自然语句（始终保留唯一 record_id）。
func (s *WorkbenchService) BuildDispatchPromptDraft(ctx context.Context, _ Actor, snapshots []model.SnapshotItem, userNote, mode string, includeBackground ...bool) DispatchPromptDraftResult {
	note := strings.TrimSpace(userNote)
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		if note != "" {
			mode = "polish"
		} else {
			mode = "generate"
		}
	}
	wantBg := len(includeBackground) > 0 && includeBackground[0]

	var bgContext string
	if wantBg {
		if msg, ok, err := s.projectBackgroundMessage(""); err == nil && ok && strings.TrimSpace(msg.Content) != "" {
			bgContext = clipRunes(msg.Content, 1500)
		}
	}

	if len(snapshots) == 0 && note == "" && bgContext == "" {
		return DispatchPromptDraftResult{
			Prompt:    "",
			AIUsed:    false,
			ItemCount: 0,
		}
	}

	aiCtx, cancel := context.WithTimeout(ctx, dispatchDraftTimeout)
	defer cancel()

	temp := 0.35
	promptBody := buildDispatchDraftUserPrompt(snapshots, note, mode, bgContext)
	reply, err := s.AIChat(aiCtx, []ChatMessage{
		{Role: "system", Content: dispatchDraftSystemPrompt},
		{Role: "user", Content: promptBody},
	}, AIChatOptions{MaxTokens: 600, Temperature: &temp, NoThinking: true})
	if err != nil {
		log.Printf("⚠️ AI 生成发起提示词降级 (items=%d, mode=%s): %v", len(snapshots), mode, err)
		return DispatchPromptDraftResult{
			Title:          buildNaturalFallbackTitle(snapshots),
			Prompt:         buildNaturalFallbackPrompt(snapshots, note),
			AIUsed:         false,
			FallbackReason: dispatchFallbackReason(err),
			ItemCount:      len(snapshots),
		}
	}

	aiTitle, aiPrompt := parseAIDispatchDraftReply(reply)
	cleaned := sanitizeAIDispatchPrompt(aiPrompt, snapshots)
	if strings.TrimSpace(cleaned) == "" {
		log.Printf("⚠️ AI 生成发起提示词返回为空，已降级 (items=%d, raw_len=%d)", len(snapshots), len(reply))
		return DispatchPromptDraftResult{
			Title:          buildNaturalFallbackTitle(snapshots),
			Prompt:         buildNaturalFallbackPrompt(snapshots, note),
			AIUsed:         false,
			FallbackReason: "AI 返回内容为空，已切换自然语言默认文案",
			ItemCount:      len(snapshots),
		}
	}
	title := clipDispatchTitle(aiTitle)
	if title == "" {
		title = buildNaturalFallbackTitle(snapshots)
	}
	return DispatchPromptDraftResult{
		Title:     title,
		Prompt:    cleaned,
		AIUsed:    true,
		ItemCount: len(snapshots),
	}
}

const dispatchDraftSystemPrompt = `你正在帮一名研发同事提炼一个飞书协同话题标题，并起草一段发给研发助手的开场白。
请严格输出合法 JSON（不要 Markdown 代码块、不要多余说明），格式如下：
{"title":"20字以内的精炼标题","prompt":"第一人称自然总结正文"}

严格遵守以下约束：
1. title（会话标题）：提炼本次要解决的核心问题或事项，控制在 8～20 个字以内（绝对不超过 20 字），去掉“清单中”“工作台”等冗余词，不要直接照抄或机械截断长句子。
2. prompt（正文）：
   - 必须**真正总结并整合**条目的核心背景与诉求（例如结合类型/模块/问题现象/要求，浓缩成同事口头交代任务的口吻），**绝对不要把长标题或字段原文原封不动罗列、照抄成清单**！
   - 使用第一人称自然口语（“请帮我看下…”、“我这边想推进…”），总字数 60～180 字（多条时控制在 200 字内）。
   - 严禁出现发起人姓名或“用户/发起人”等第三人称，严禁使用【】方括号标签、Emoji 图标、Markdown 标题（#、##）、列表符号（- / 1.）或“类型BUG、优先级P2”这类字段键值拼接。
   - 把输入中给出的真实 record_id 和 table_id 自然放入句中或句末括号内（禁止编造占位符，必须原样写出输入里提供的真实 ID）；若字段中带设计文档/FS 链接 URL，也请保留真实 URL。
   - 若输入包含同事自己的草稿或补充要求，将其诉求自然融进总结里，不编造条目里没有的事实。`

func buildDispatchDraftUserPrompt(snapshots []model.SnapshotItem, userNote, mode, bgContext string) string {
	var sb strings.Builder
	if bgContext != "" {
		sb.WriteString("项目背景补充参考（仅挑与本次诉求相关的技术栈、约束或上下文自然带入，绝不输出密码/Token 等敏感信息）：\n")
		sb.WriteString(bgContext)
		sb.WriteString("\n\n")
	}
	if mode == "polish" && userNote != "" {
		sb.WriteString("下面是同事自己写的草稿或模板文本，请提炼成 20 字以内标题，并将正文改写为第一人称、去模板化、自然精炼的总结口吻：\n")
		sb.WriteString(clipRunes(userNote, 1200))
		sb.WriteString("\n\n")
	} else if userNote != "" {
		sb.WriteString("同事额外补充的诉求：\n")
		sb.WriteString(clipRunes(userNote, 800))
		sb.WriteString("\n\n")
	}
	if len(snapshots) > 0 {
		sb.WriteString(fmt.Sprintf("本次选中的关联条目（共 %d 项，请提炼总结核心事项，并必须逐条保留唯一 record_id）：\n", len(snapshots)))
		for i, item := range snapshots {
			sb.WriteString(fmt.Sprintf("%d) 清单：%s | table_id：%s | record_id：%s",
				i+1, nonEmptyOrDash(item.ListName), nonEmptyOrDash(item.TableID), item.RecordID))
			if item.Code != "" {
				sb.WriteString(" | 编号：" + item.Code)
			}
			sb.WriteString(" | 原标题：" + nonEmptyOrDash(item.Title))
			sb.WriteString("\n")
			keys := sortedFieldKeys(item.Fields, 10)
			for _, k := range keys {
				v := strings.TrimSpace(item.Fields[k])
				if v == "" || v == item.Title {
					continue
				}
				sb.WriteString(fmt.Sprintf("   - %s：%s\n", k, clipRunes(v, 180)))
			}
			linkKeys := sortedFieldKeys(item.Links, 5)
			for _, k := range linkKeys {
				u := strings.TrimSpace(item.Links[k])
				if u != "" {
					sb.WriteString(fmt.Sprintf("   - %s链接：%s\n", k, u))
				}
			}
		}
	}
	return sb.String()
}

func parseAIDispatchDraftReply(raw string) (title string, prompt string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "```") {
		if idx := strings.Index(trimmed, "\n"); idx >= 0 {
			trimmed = trimmed[idx+1:]
		}
		trimmed = strings.TrimSuffix(trimmed, "```")
		trimmed = strings.TrimSpace(trimmed)
	}
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		var parsed struct {
			Title  string `json:"title"`
			Prompt string `json:"prompt"`
		}
		if err := json.Unmarshal([]byte(trimmed[start:end+1]), &parsed); err == nil && strings.TrimSpace(parsed.Prompt) != "" {
			return strings.TrimSpace(parsed.Title), strings.TrimSpace(parsed.Prompt)
		}
	}
	return "", s
}

func clipDispatchTitle(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	s = reAILeadingTag.ReplaceAllString(s, "")
	s = strings.Trim(s, "「」\"'“”。，、 ")
	r := []rune(s)
	if len(r) > dispatchTitleMaxRunes {
		return strings.TrimRight(string(r[:dispatchTitleMaxRunes]), "，。、：:；; ")
	}
	return s
}

func buildNaturalFallbackTitle(snapshots []model.SnapshotItem) string {
	if len(snapshots) == 0 {
		return ""
	}
	first := snapshots[0]
	base := strings.TrimSpace(first.Title)
	if base == "" {
		base = strings.TrimSpace(first.ListName)
	}
	if first.Code != "" && !strings.HasPrefix(base, first.Code) {
		base = strings.TrimSpace(first.Code + " " + base)
	}
	if len(snapshots) == 1 {
		return clipDispatchTitle(base)
	}
	suffix := fmt.Sprintf("等%d项", len(snapshots))
	room := dispatchTitleMaxRunes - len([]rune(suffix))
	r := []rune(base)
	if len(r) > room {
		r = r[:room]
	}
	return strings.TrimRight(string(r), "，。、：:；; ") + suffix
}

var (
	reAIHeadingPrefix  = regexp.MustCompile(`(?m)^\s{0,3}#{1,6}\s+`)
	reAIBracketLine    = regexp.MustCompile(`(?m)^\s*【[^】\r\n]{1,20}】\s*[：:]?\s*$`)
	reAILeadingTag     = regexp.MustCompile(`【([^】\r\n]{1,16})】\s*[：:]?\s*`)
	reAIPlaceholderTag = regexp.MustCompile(`[（(]\s*(?:recXXXX|tblXXXX)(?:\s*[，,、/]\s*(?:表\s*)?(?:recXXXX|tblXXXX))*\s*[）)]`)
)

func sanitizeAIDispatchPrompt(raw string, snapshots []model.SnapshotItem) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "```text")
	s = strings.TrimPrefix(s, "```markdown")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.TrimSpace(s)
	s = reAIBracketLine.ReplaceAllString(s, "")
	s = reAIHeadingPrefix.ReplaceAllString(s, "")
	s = reAILeadingTag.ReplaceAllString(s, "")
	s = reAIPlaceholderTag.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return ensureRecordIDsIncluded(s, snapshots)
}

func ensureRecordIDsIncluded(text string, snapshots []model.SnapshotItem) string {
	if len(snapshots) == 0 {
		return text
	}
	var missing []string
	var tableID string
	for _, it := range snapshots {
		if tableID == "" && strings.TrimSpace(it.TableID) != "" {
			tableID = strings.TrimSpace(it.TableID)
		}
		if it.RecordID != "" && !strings.Contains(text, it.RecordID) {
			missing = append(missing, it.RecordID)
		}
	}
	if len(missing) == 0 {
		return text
	}
	if tableID != "" && !strings.Contains(text, tableID) {
		return fmt.Sprintf("%s（条目 ID：%s，所属表：%s）", strings.TrimRight(text, "。 \n"), strings.Join(missing, "、"), tableID)
	}
	return fmt.Sprintf("%s（条目 ID：%s）", strings.TrimRight(text, "。 \n"), strings.Join(missing, "、"))
}

func buildNaturalFallbackPrompt(snapshots []model.SnapshotItem, userNote string) string {
	note := strings.TrimSpace(userNote)
	if len(snapshots) == 0 {
		return note
	}
	var parts []string
	var docLinks []string
	seenLink := map[string]bool{}
	tableID := ""
	for _, it := range snapshots {
		if tableID == "" && strings.TrimSpace(it.TableID) != "" {
			tableID = strings.TrimSpace(it.TableID)
		}
		label := clipRunes(strings.TrimSpace(it.Title), 28)
		if it.Code != "" && !strings.HasPrefix(label, it.Code) {
			label = strings.TrimSpace(it.Code + " " + label)
		}
		if label == "" {
			label = "未命名条目"
		}
		if it.RecordID != "" {
			parts = append(parts, fmt.Sprintf("「%s」（%s）", label, it.RecordID))
		} else {
			parts = append(parts, fmt.Sprintf("「%s」", label))
		}
		for _, k := range sortedFieldKeys(it.Links, 3) {
			u := strings.TrimSpace(it.Links[k])
			if u != "" && !seenLink[u] {
				seenLink[u] = true
				docLinks = append(docLinks, fmt.Sprintf("%s：%s", k, u))
			}
		}
	}

	var sb strings.Builder
	if len(snapshots) == 1 {
		sb.WriteString("请帮我看下 ")
		sb.WriteString(parts[0])
		if tableID != "" {
			sb.WriteString(fmt.Sprintf("（表 %s）", tableID))
		}
		if desc := firstSummarySnippet(snapshots[0]); desc != "" {
			sb.WriteString("，主要是")
			sb.WriteString(desc)
		}
		sb.WriteString("。")
	} else {
		sb.WriteString(fmt.Sprintf("请帮我一起处理这 %d 项", len(snapshots)))
		if tableID != "" {
			sb.WriteString(fmt.Sprintf("（表 %s）", tableID))
		}
		sb.WriteString("：")
		sb.WriteString(strings.Join(parts, "、"))
		sb.WriteString("。")
	}
	if len(docLinks) > 0 {
		sb.WriteString("\n相关文档见 ")
		sb.WriteString(strings.Join(docLinks, "，"))
		sb.WriteString("。")
	}
	if note != "" {
		sb.WriteString("\n\n")
		sb.WriteString(ensureRecordIDsIncluded(note, snapshots))
	} else {
		sb.WriteString(" 先帮我结合当前代码梳理一下解决思路。")
	}
	return sb.String()
}

func firstSummarySnippet(it model.SnapshotItem) string {
	for _, name := range []string{"问题描述", "需求描述", "描述", "说明", "背景", "改前→改后", "现象"} {
		if v := strings.TrimSpace(it.Fields[name]); v != "" && v != it.Title {
			return clipRunes(strings.ReplaceAll(v, "\n", " "), 80)
		}
	}
	return ""
}

func dispatchFallbackReason(err error) string {
	if err == nil {
		return ""
	}
	if strings.Contains(err.Error(), ErrAINotConfigured.Error()) {
		return "项目尚未配置 AI 模型，已使用自然语言默认文案"
	}
	return "AI 整理暂时不可用，已切换自然语言默认文案"
}

func sortedFieldKeys(m map[string]string, limit int) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	return keys
}

func clipRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func nonEmptyOrDash(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "-"
	}
	return s
}
