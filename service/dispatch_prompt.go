package service

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"ibpc-workbench/model"
)

const dispatchDraftTimeout = 12 * time.Second

// DispatchPromptDraftResult AI 生成/润色发起会话自然语言提示词的结果
type DispatchPromptDraftResult struct {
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

// BuildDispatchPromptDraft 根据当前用户有权看到的条目快照（及可选手写补充）生成第一人称自然交互消息文本。
// 若未配置 AI 或调用超时/失败，自动降级为干净的无结构化自然语句（始终带上唯一 record_id）。
func (s *WorkbenchService) BuildDispatchPromptDraft(ctx context.Context, _ Actor, snapshots []model.SnapshotItem, userNote, mode string) DispatchPromptDraftResult {
	note := strings.TrimSpace(userNote)
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		if note != "" {
			mode = "polish"
		} else {
			mode = "generate"
		}
	}

	if len(snapshots) == 0 && note == "" {
		return DispatchPromptDraftResult{
			Prompt:    "",
			AIUsed:    false,
			ItemCount: 0,
		}
	}

	aiCtx, cancel := context.WithTimeout(ctx, dispatchDraftTimeout)
	defer cancel()

	temp := 0.35
	promptBody := buildDispatchDraftUserPrompt(snapshots, note, mode)
	reply, err := s.AIChat(aiCtx, []ChatMessage{
		{Role: "system", Content: dispatchDraftSystemPrompt},
		{Role: "user", Content: promptBody},
	}, AIChatOptions{MaxTokens: 500, Temperature: &temp})
	if err != nil {
		return DispatchPromptDraftResult{
			Prompt:         buildNaturalFallbackPrompt(snapshots, note),
			AIUsed:         false,
			FallbackReason: dispatchFallbackReason(err),
			ItemCount:      len(snapshots),
		}
	}

	cleaned := sanitizeAIDispatchPrompt(reply, snapshots)
	if strings.TrimSpace(cleaned) == "" {
		return DispatchPromptDraftResult{
			Prompt:         buildNaturalFallbackPrompt(snapshots, note),
			AIUsed:         false,
			FallbackReason: "AI 返回内容为空，已切换自然语言默认文案",
			ItemCount:      len(snapshots),
		}
	}
	return DispatchPromptDraftResult{
		Prompt:    cleaned,
		AIUsed:    true,
		ItemCount: len(snapshots),
	}
}

const dispatchDraftSystemPrompt = `你正在帮一名研发同事起草一条发到飞书协同话题里的开场消息。
严格遵守以下要求：
1. 第一人称自然口语：用“请帮我…”、“我这边想推进…”、“麻烦看下…”等日常同事沟通口吻。严禁出现发起人姓名，也不要出现“发起人”、“用户希望”等第三人称表述。
2. 完全去结构化：严禁使用任何【】方括号标签（如【任务协同】【需求描述】）、严禁使用 Emoji 图标、严禁 Markdown 标题（#、##）、严禁 JSON/代码块、严禁罗列“字段名：字段值”表单清单。控制为 1 到 3 段紧凑自然的话，总字数 70～220 字左右。
3. 必须保留唯一条目 ID：对于给定的每一条多维表格记录，必须在正文中自然且完整地保留其唯一 record_id（例如放在括号里：recXXXX）；若有 table_id，至少在相关条目的括号或句末带上一次（如 tblXXXX）。若记录包含功能文档或设计链接 URL，也请保留真实 URL。
4. 忠实原文与意图：只总结输入里真正给出的事实，不编造额外进度、技术栈或客套废话；如果同时提供了同事自己写的一段补充或草稿，把他的核心诉求和所选条目无缝融合成一段自然沟通的话。
5. 直接输出最终可发送的纯文本/轻量链接正文，不要加引号或前言解释。`

func buildDispatchDraftUserPrompt(snapshots []model.SnapshotItem, userNote, mode string) string {
	var sb strings.Builder
	if mode == "polish" && userNote != "" {
		sb.WriteString("下面是同事自己写的草稿或模板文本，请把它改为第一人称、去模板化、自然口语的表达（去掉【】标签、Markdown 标题和机械表单感）：\n")
		sb.WriteString(clipRunes(userNote, 1200))
		sb.WriteString("\n\n")
	} else if userNote != "" {
		sb.WriteString("同事额外补充的诉求：\n")
		sb.WriteString(clipRunes(userNote, 800))
		sb.WriteString("\n\n")
	}
	if len(snapshots) > 0 {
		sb.WriteString(fmt.Sprintf("本次选中的关联条目（共 %d 项，必须逐条保留其唯一 record_id）：\n", len(snapshots)))
		for i, item := range snapshots {
			sb.WriteString(fmt.Sprintf("%d) 清单：%s | table_id：%s | record_id：%s",
				i+1, nonEmptyOrDash(item.ListName), nonEmptyOrDash(item.TableID), item.RecordID))
			if item.Code != "" {
				sb.WriteString(" | 编号：" + item.Code)
			}
			sb.WriteString(" | 标题：" + nonEmptyOrDash(item.Title))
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

var (
	reAIHeadingPrefix = regexp.MustCompile(`(?m)^\s{0,3}#{1,6}\s+`)
	reAIBracketLine   = regexp.MustCompile(`(?m)^\s*【[^】\r\n]{1,20}】\s*[：:]?\s*$`)
	reAILeadingTag    = regexp.MustCompile(`【([^】\r\n]{1,16})】\s*[：:]?\s*`)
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
		label := strings.TrimSpace(it.Title)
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
		sb.WriteString("请帮我推进 ")
		sb.WriteString(parts[0])
		if tableID != "" {
			sb.WriteString(fmt.Sprintf("（表 %s）", tableID))
		}
		// 附上一条最核心的描述信息（如描述/说明/问题描述），不罗列全表
		if desc := firstSummarySnippet(snapshots[0]); desc != "" {
			sb.WriteString("，主要涉及")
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
		sb.WriteString(" 先帮我结合当前代码梳理一下处理方案。")
	}
	return sb.String()
}

func firstSummarySnippet(it model.SnapshotItem) string {
	for _, name := range []string{"问题描述", "需求描述", "描述", "说明", "背景", "改前→改后", "现象"} {
		if v := strings.TrimSpace(it.Fields[name]); v != "" && v != it.Title {
			return clipRunes(strings.ReplaceAll(v, "\n", " "), 100)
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
