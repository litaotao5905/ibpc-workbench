package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ibpc-workbench/model"
)

const (
	insightMaxSessions       = 30
	insightMaxMessages       = 24
	insightMaxRecordsPerList         = 160
	insightMaxTemplateRecordsPerList = 2000
	insightMaxConversations  = 60
	insightMaxMessageExcerpt = 8
)

var (
	insightStoreMu        sync.Mutex
	insightIDPattern      = regexp.MustCompile(`^ins_[a-f0-9]{24}$`)
	insightCredentialLine = regexp.MustCompile(`(?i)(api[_ -]?key|token|password|secret|ssh[_ -]?key|私钥|密码|密钥|凭据)["']?\s*[:=：]\s*(?:"(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*'|\S+)`)
	insightRawToken       = regexp.MustCompile(`(?i)\b(?:gh[pousr]_[a-z0-9]{15,}|sk-[a-z0-9_-]{18,}|xox[baprs]-[a-z0-9-]{12,}|[ut]-[a-z0-9_-]{20,}|Bearer[ \t]+[a-z0-9._~+/-]+=*)`)
	insightPrivateKey     = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
	insightSensitiveField = regexp.MustCompile(`(?i)(token|secret|password|credential|ssh|api.?key|密钥|密码|私钥|凭据|授权|账号|手机号|电话|邮箱|身份证|服务器|内网|host|connection|git|cookie|session|个人信息)`)
	insightStatusField    = regexp.MustCompile(`(?i)(状态|进展|status|阶段)`)
	insightDateField      = regexp.MustCompile(`(?i)(截止|计划完成|预计完成|开发完成时间|交付日期|deadline|due.?date)`)
	insightAssigneeField  = regexp.MustCompile(`(?i)(负责人|负责功能|责任人|开发人员|测试人员|指派给|经办人|处理人|执行人|assignee|^owner$|assigned[ _-]*to)`)
	insightPriorityField  = regexp.MustCompile(`(?i)(优先级|^优先度$|priority)`)
	insightUpdatedField   = regexp.MustCompile(`(?i)(更新[日时]|修改[日时]|编辑[日时]|updated|modified|last[ _-]*update)`)
)

type InsightBackgroundExcerpt struct {
	EvidenceID string `json:"evidence_id"`
	Name       string `json:"name"`
	Text       string `json:"text"`
}
type InsightRecord struct {
	EvidenceID string            `json:"evidence_id"`
	RecordID   string            `json:"record_id,omitempty"`
	Title      string            `json:"title"`
	Fields     map[string]string `json:"fields"`
}
type InsightListSnapshot struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Total          int             `json:"total"`
	Statuses       map[string]int  `json:"status_distribution,omitempty"`
	Completed      int             `json:"completed_known"`
	CompletionRate float64         `json:"completion_rate_pct"`
	StatusField    string          `json:"status_field,omitempty"`
	Overdue        int             `json:"overdue_confirmed"`
	AssigneeCounts map[string]int  `json:"assignee_counts"`
	PriorityCounts map[string]int  `json:"priority_counts"`
	StaleCount     int             `json:"stale_count"`
	MyOpenCount    int             `json:"my_open_count"`
	MyTotalCount   int             `json:"my_total_count"`
	Records        []InsightRecord `json:"sample_records"`
	SyncedAt       time.Time       `json:"synced_at"`
	SyncError      string          `json:"sync_error,omitempty"`
}
type InsightConversationSnapshot struct {
	EvidenceID string    `json:"evidence_id"`
	Title      string    `json:"title"`
	CreatedBy  string    `json:"created_by"`
	UpdatedAt  time.Time `json:"updated_at"`
	Excerpts   []string  `json:"recent_excerpts,omitempty"`
}
type InsightDataset struct {
	ProjectID           string                        `json:"project_id"`
	ProjectName         string                        `json:"project_name"`
	ViewerName          string                        `json:"viewer_name"`
	Description         string                        `json:"description"`
	BackgroundFiles     []string                      `json:"background_files"`
	WorkspaceLinks      []InsightWorkspaceLinkSummary `json:"workspace_links"`
	WorkspaceOAuthReady bool                          `json:"workspace_oauth_ready"`
	GeneratedAt         time.Time                     `json:"generated_at"`
	Lists               []InsightListSnapshot         `json:"lists"`
	Conversations       []InsightConversationSnapshot `json:"conversations"`
	Evidence            []model.InsightEvidence       `json:"evidence"`
	Warnings            []string                      `json:"warnings,omitempty"`
}

func insightSafeText(raw string, maxRunes int) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = insightPrivateKey.ReplaceAllString(raw, "[敏感内容已隐藏]")
	raw = insightRawToken.ReplaceAllString(raw, "[敏感令牌已隐藏]")
	raw = insightCredentialLine.ReplaceAllString(raw, "[敏感内容已隐藏]")
	if maxRunes < 1 {
		maxRunes = 180
	}
	r := []rune(raw)
	if len(r) > maxRunes {
		raw = string(r[:maxRunes]) + "…"
	}
	return raw
}
func insightFieldAllowed(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || insightSensitiveField.MatchString(name) {
		return false
	}
	return true
}
func insightRecordTitle(def model.ListDef, rec model.ListRecord) string {
 for _, name := range []string{def.TitleField, "开发项描述", "任务名称", "标题", "名称", "问题描述"} {
  if name != "" && rec.Fields[name] != "" && insightFieldAllowed(name) { return insightSafeText(rec.Fields[name], 90) }
 }
 return "记录 " + insightSafeText(rec.RecordID, 36)
}
func insightDate(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339, "2006-01-02", "2006/01/02", "2006-01-02 15:04", "2006-01-02 15:04:05", "2006/01/02 15:04", "2006/01/02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, raw, cellTZ); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// ProjectMemberRole resolves presentation roles. AdminIDs remains the authority for project management.
func ProjectMemberRole(p *model.Project, openID string) string {
	if p != nil && openID != "" {
		if slices.Contains(p.AdminIDs, openID) {
			return "admin"
		}
		if slices.Contains(p.MemberIDs, openID) {
			switch role := p.MemberRoles[openID]; role {
			case "executive", "pm", "dev", "qa", "member":
				return role
			}
		}
	}
	return "member"
}

func InsightDefaultLens(p *model.Project, u *model.WorkbenchUser) string {
	if u == nil {
		return "dev"
	}
	if u.Role == model.RoleAdmin {
		return "pm"
	}
	switch ProjectMemberRole(p, u.OpenID) {
	case "executive":
		return "exec"
	case "pm", "admin":
		return "pm"
	default:
		return "dev"
	}
}

func insightFieldKey(fields []model.ListField, configured string, matches func(model.ListField) bool) string {
	fallback := ""
	for _, field := range fields {
		if !insightFieldAllowed(field.Name) {
			continue
		}
		if field.Name == configured {
			return field.Name
		}
		if fallback == "" && matches(field) {
			fallback = field.Name
		}
	}
	return fallback
}

func insightAssignees(raw string) []string {
	names := strings.FieldsFunc(raw, func(r rune) bool { return strings.ContainsRune("、,，;；\n", r) })
	out := names[:0]
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name != "" && !slices.ContainsFunc(out, func(prior string) bool { return strings.EqualFold(prior, name) }) {
			out = append(out, name)
		}
	}
	return out
}
func insightCompleteStatus(s string) bool {
	s = strings.TrimSpace(strings.ToLower(s))
	switch s {
	case "已完成", "完成", "done", "completed", "closed", "已关闭", "已验收", "通过", "已上线":
		return true
	}
	return false
}
func insightEvidenceKey(kind, listID, id string) string {
	switch kind {
	case "record":
		return "r:" + listID + ":" + id
	case "conversation":
		return "c:" + id
	default:
		return "p:" + id
	}
}

// BuildInsightDatasetForViewer uses the viewer's authorized list view for the current project.
func (s *WorkbenchService) BuildInsightDatasetForViewer(openID string, systemAdmin bool) (InsightDataset, error) {
	return s.buildInsightDatasetForViewer(openID, systemAdmin, insightMaxRecordsPerList)
}

// BuildInsightTemplateDatasetForViewer returns the full authorized record set for sandbox templates (higher cap).
func (s *WorkbenchService) BuildInsightTemplateDatasetForViewer(openID string, systemAdmin bool) (InsightDataset, error) {
	return s.buildInsightDatasetForViewer(openID, systemAdmin, insightMaxTemplateRecordsPerList)
}

func (s *WorkbenchService) buildInsightDatasetForViewer(openID string, systemAdmin bool, maxRecordsPerList int) (InsightDataset, error) {
	id := s.projectID
	if id == "" {
		id = "default"
	}
	project := s.GetProject(id)
	d := InsightDataset{ProjectID: id, GeneratedAt: time.Now(), Lists: []InsightListSnapshot{}, Conversations: []InsightConversationSnapshot{}, Evidence: []model.InsightEvidence{}, WorkspaceLinks: []InsightWorkspaceLinkSummary{}}
	if project == nil {
		return d, nil
	}
	viewerName := ""
	if s.accountStore != nil && openID != "" {
		if viewer := s.accountStore.UserByOpenID(openID); viewer != nil {
			viewerName = strings.TrimSpace(viewer.Name)
			d.ViewerName = insightSafeText(viewerName, 100)
		}
	}
	d.ProjectName = insightSafeText(project.Name, 90)
	d.Description = insightSafeText(project.Description, 1700)
	workspaceLinks := s.InsightWorkspaceLinksForViewer(openID)
	if len(workspaceLinks) > 0 {
		auth := s.accountStore.GetUserAuthByOpenID(openID)
		for _, link := range workspaceLinks {
			n := insightWorkspaceEntry(link)
			d.WorkspaceLinks = append(d.WorkspaceLinks, InsightWorkspaceLinkSummary{
				Source: insightSafeText(n.Source, 16), Kind: insightSafeText(n.Kind, 16), Token: n.Token, SpaceID: n.SpaceID,
				ObjType: insightWorkspaceSafeText(n.ObjType, 32, auth), Name: insightWorkspaceSafeText(n.Name, 120, auth), Scope: n.Scope,
			})
		}
		d.WorkspaceOAuthReady = s.insightWorkspaceAuthError(openID) == nil
		if !d.WorkspaceOAuthReady {
			d.Warnings = append(d.Warnings, fmt.Sprintf("全局/个人工作区已配置 %d 项资料，但当前账号飞书个人授权未完成或已过期，相关文件暂无法读取。请在个人设置中完成飞书授权。", len(workspaceLinks)))
		}
	}
	devPriorityField := strings.TrimSpace(s.cfg.Snapshot().Bitable.FieldMapping.Priority)
	if systemAdmin {
		for _, f := range project.BackgroundFiles {
			d.BackgroundFiles = append(d.BackgroundFiles, insightSafeText(f.Name, 110))
			d.Evidence = append(d.Evidence, model.InsightEvidence{ID: "b:" + f.ID, Kind: "background", Title: insightSafeText(f.Name, 110)})
		}
	} else {
		d.Warnings = append(d.Warnings, "普通成员尚未验证飞书会话和背景附件的源权限，暂不纳入分析")
	}
	known := make(map[string]bool)
	// The store returns definitions in display order, including stable tie-breakers.
	defs := s.store.ListListDefs()
	caches := make([]*model.ListCache, len(defs))
	errs := make([]error, len(defs))
	var wg sync.WaitGroup
	for i, def := range defs {
		if def == nil {
			continue
		}
		wg.Add(1)
		go func(i int, listID string) {
			defer wg.Done()
			caches[i], errs[i] = s.ListDataForViewer(listID, openID, systemAdmin, false)
		}(i, def.ID)
	}
	wg.Wait()
	now := d.GeneratedAt.In(cellTZ)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	staleCutoff := now.Add(-72 * time.Hour)
	for i, def := range defs {
		if def == nil {
			continue
		}
		if errs[i] != nil {
			return d, errs[i]
		}
		cache := caches[i]
		if cache == nil {
			d.Warnings = append(d.Warnings, "清单「"+def.Name+"」尚未同步，无法分析")
			continue
		}
		item := InsightListSnapshot{
			ID: def.ID, Name: insightSafeText(def.Name, 80), Total: len(cache.Records),
			Statuses: map[string]int{}, AssigneeCounts: map[string]int{}, PriorityCounts: map[string]int{},
			SyncedAt: cache.LastSyncedAt, SyncError: insightSafeText(cache.LastError, 160), Records: []InsightRecord{},
		}
		d.Evidence = append(d.Evidence, model.InsightEvidence{ID: "l:" + def.ID, Kind: "list", Title: insightSafeText(def.Name, 80), ListID: def.ID})
		statusKey := insightFieldKey(cache.Fields, "", func(f model.ListField) bool { return insightStatusField.MatchString(f.Name) })
		dateKey := insightFieldKey(cache.Fields, "", func(f model.ListField) bool { return insightDateField.MatchString(f.Name) })
		assigneeKey := insightFieldKey(cache.Fields, def.AssigneeField, func(f model.ListField) bool { return insightAssigneeField.MatchString(f.Name) })
		configuredPriority := ""
		if def.Kind == model.ListKindDevelopment {
			configuredPriority = devPriorityField
		}
		priorityKey := insightFieldKey(cache.Fields, configuredPriority, func(f model.ListField) bool { return insightPriorityField.MatchString(f.Name) })
		updatedKey := insightFieldKey(cache.Fields, "", func(f model.ListField) bool {
			return f.Type == 1002 || f.UIType == "ModifiedTime" || insightUpdatedField.MatchString(f.Name)
		})
		item.StatusField = statusKey
		for _, rec := range cache.Records {
			status := strings.TrimSpace(rec.Fields[statusKey])
			completed := insightCompleteStatus(status)
			open := statusKey != "" && !completed
			if statusKey != "" {
				if status == "" {
					status = "未填写"
				}
				item.Statuses[insightSafeText(status, 60)]++
				if completed {
					item.Completed++
				}
			}
			if priorityKey != "" {
				if priority := insightSafeText(rec.Fields[priorityKey], 60); priority != "" {
					item.PriorityCounts[priority]++
				}
			}
			if assigneeKey != "" {
				myItem := false
				for _, name := range insightAssignees(rec.Fields[assigneeKey]) {
					if open {
						item.AssigneeCounts[insightSafeText(name, 100)]++
					}
					if viewerName != "" && strings.EqualFold(name, viewerName) {
						myItem = true
					}
				}
				if myItem {
					item.MyTotalCount++
					if open {
						item.MyOpenCount++
					}
				}
			}
			if open && dateKey != "" {
				if dt, ok := insightDate(rec.Fields[dateKey]); ok && dt.Before(today) {
					item.Overdue++
				}
			}
			if open && updatedKey != "" {
				if dt, ok := insightDate(rec.Fields[updatedKey]); ok && !dt.After(staleCutoff) {
					item.StaleCount++
				}
			}
			if len(item.Records) >= maxRecordsPerList {
				continue
			}
			fields := map[string]string{}
			keys := make([]string, 0, len(rec.Fields))
			for k := range rec.Fields {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if len(fields) >= 16 {
					break
				}
				if !insightFieldAllowed(k) {
					continue
				}
				val := insightSafeText(rec.Fields[k], 220)
				if val != "" {
					fields[k] = val
				}
			}
			eid := insightEvidenceKey("record", def.ID, rec.RecordID)
			item.Records = append(item.Records, InsightRecord{EvidenceID: eid, RecordID: rec.RecordID, Title: insightRecordTitle(*def, rec), Fields: fields})
			if !known[eid] {
				d.Evidence = append(d.Evidence, model.InsightEvidence{ID: eid, Kind: "record", Title: insightRecordTitle(*def, rec), ListID: def.ID, RecordID: rec.RecordID})
				known[eid] = true
			}
		}
		if statusKey != "" && item.Total > 0 {
			item.CompletionRate = float64(int(float64(item.Completed)*1000/float64(item.Total)+0.5)) / 10
		}
		if maxRecordsPerList == insightMaxRecordsPerList && len(cache.Records) > len(item.Records) {
			d.Warnings = append(d.Warnings, fmt.Sprintf("清单「%s」共有 %d 条记录；明细采样前 %d 条，分布统计仍使用全量缓存", def.Name, len(cache.Records), len(item.Records)))
		}
		if cache.LastError != "" {
			d.Warnings = append(d.Warnings, "清单「"+def.Name+"」最近一次同步失败")
		}
		d.Lists = append(d.Lists, item)
	}
	if systemAdmin && s.RequireChatMember(openID, s.ProjectChatID()) == nil {
		convs := s.store.GetAllConversations()
		sort.Slice(convs, func(i, j int) bool { return convs[i].LastMessageAt.After(convs[j].LastMessageAt) })
		for _, c := range convs {
			if len(d.Conversations) >= insightMaxConversations {
				break
			}
			if c == nil {
				continue
			}
			eid := insightEvidenceKey("conversation", "", c.ID)
			item := InsightConversationSnapshot{EvidenceID: eid, Title: insightSafeText(c.Title, 100), CreatedBy: insightSafeText(c.CreatorName, 60), UpdatedAt: c.LastMessageAt}
			msgs := s.store.GetMessagesByConversationID(c.ID)
			start := len(msgs) - insightMaxMessageExcerpt
			if start < 0 {
				start = 0
			}
			for _, msg := range msgs[start:] {
				if msg == nil || msg.SenderType == "system" || msg.MsgType == "system" {
					continue
				}
				// The initial task dispatch may include a private credential document link.
				// Exclude likely credential messages rather than forwarding them to a model.
				content := msg.Content
				if c.DocURL != "" && strings.Contains(content, c.DocURL) {
					continue
				}
				if c.DocToken != "" && strings.Contains(content, c.DocToken) {
					continue
				}
				if strings.Contains(content, "私密开发机") || strings.Contains(content, "私密文档") {
					continue
				}
				if t := insightSafeText(content, 250); t != "" {
					item.Excerpts = append(item.Excerpts, t)
				}
			}
			d.Conversations = append(d.Conversations, item)
			d.Evidence = append(d.Evidence, model.InsightEvidence{ID: eid, Kind: "conversation", Title: item.Title, ConvID: c.ID})
		}
		if len(convs) > insightMaxConversations {
			d.Warnings = append(d.Warnings, "会话文本仅采样最近的 60 条会话，不能将其当作完整历史")
		}
	}
	return d, nil
}

// InsightBackgroundExcerpts reads only the current project's explicit background uploads.
// It never resolves arbitrary links or uses personal SSH/Git credentials.
func (s *WorkbenchService) InsightBackgroundExcerpts() ([]InsightBackgroundExcerpt, []string) {
 out:=[]InsightBackgroundExcerpt{}
 warnings:=[]string{}
 id:=s.projectID
 if id==""{id="default"}
 p:=s.GetProject(id)
 if p==nil{return out,warnings}
 for _,f:=range p.BackgroundFiles{
  if len(out)>=5{break}
  _,res,err:=s.ProjectBackgroundFile(f.ID)
  if err!=nil||res==nil{warnings=append(warnings,"项目背景文件无法读取："+insightSafeText(f.Name,80));continue}
  part,err:=projectBackgroundContext(ListAttachment{Name:f.Name,Data:res.Data})
  if err!=nil{warnings=append(warnings,"背景文件无法提取文本："+insightSafeText(f.Name,80));continue}
  lines:=strings.Split(part.Text,"\n")
  clean:=make([]string,0,len(lines))
  for _,line:=range lines{
   if insightCredentialLine.MatchString(line)||insightRawToken.MatchString(line) {
    clean=append(clean,"[敏感内容已隐藏]")
   }else {
    clean=append(clean,insightSafeText(line,240))
   }
  }
  text:=insightSafeText(strings.Join(clean,"\n"),2600)
  if text!=""{out=append(out,InsightBackgroundExcerpt{EvidenceID:"b:"+f.ID,Name:insightSafeText(f.Name,110),Text:text})}
 }
 return out,warnings
}

// PurgeLegacyInsightHistory removes the former server-side AI analysis archive.
// The dashboard no longer stores or lists analysis history. Call once at service
// startup after backing up the data directory if prior reports must be retained.
func PurgeLegacyInsightHistory(dataDir string) error {
 if strings.TrimSpace(dataDir)=="" {return fmt.Errorf("data dir required")}
 return os.RemoveAll(filepath.Join(dataDir,"insight-history"))
}

type InsightSessionInfo struct {
 ID string `json:"id"`
 Title string `json:"title"`
 UpdatedAt time.Time `json:"updated_at"`
}
func insightSessionPath(dataDir, openID string) string {
 sum:=sha256.Sum256([]byte(openID))
 return filepath.Join(dataDir,"insight-history",hex.EncodeToString(sum[:16])+".json")
}
func readInsightSessions(path string) ([]model.InsightSession,error) {
 b,err:=os.ReadFile(path)
 if errors.Is(err,os.ErrNotExist) {return []model.InsightSession{},nil}
 if err!=nil {return nil,err}
 var list []model.InsightSession
 if err:=json.Unmarshal(b,&list);err!=nil{return nil,err}
 return list,nil
}
func writeInsightSessions(path string,sessions []model.InsightSession)error{
 if err:=os.MkdirAll(filepath.Dir(path),0o700);err!=nil{return err}
 b,err:=json.Marshal(sessions);if err!=nil{return err}
 f,err:=os.CreateTemp(filepath.Dir(path),".insights-*")
 if err!=nil{return err}
 name:=f.Name()
 defer os.Remove(name)
 if _,err=f.Write(b);err!=nil {f.Close();return err}
 if err=f.Sync();err!=nil{f.Close();return err}
 if err=f.Chmod(0o600);err!=nil{f.Close();return err}
 if err=f.Close();err!=nil{return err}
 return os.Rename(name,path)
}
func (s *WorkbenchService) insightPath(openID string) string {
 return insightSessionPath(s.cfg.Snapshot().Server.DataDir,openID)
}
func (s *WorkbenchService) ListInsightSessions(openID string)([]InsightSessionInfo,error){
 insightStoreMu.Lock();defer insightStoreMu.Unlock()
 ss,err:=readInsightSessions(s.insightPath(openID));if err!=nil{return nil,err}
 out:=make([]InsightSessionInfo,0,len(ss))
 for _,s:=range ss {out=append(out,InsightSessionInfo{ID:s.ID,Title:s.Title,UpdatedAt:s.UpdatedAt})}
 return out,nil
}
func (s *WorkbenchService) GetInsightSession(openID,id string)(*model.InsightSession,error){
 if !insightIDPattern.MatchString(id){return nil,os.ErrNotExist}
 insightStoreMu.Lock();defer insightStoreMu.Unlock()
 ss,err:=readInsightSessions(s.insightPath(openID));if err!=nil{return nil,err}
 for _,session:=range ss {if session.ID==id{cp:=session;return &cp,nil}}
 return nil,os.ErrNotExist
}
func (s *WorkbenchService) SaveInsightSession(openID string,session model.InsightSession)error{
 if openID=="" || !insightIDPattern.MatchString(session.ID){return fmt.Errorf("invalid insight session")}
 insightStoreMu.Lock();defer insightStoreMu.Unlock()
 path:=s.insightPath(openID)
 ss,err:=readInsightSessions(path);if err!=nil{return err}
 for i:=range ss {if ss[i].ID==session.ID{ss=append(ss[:i],ss[i+1:]...);break}}
 if len(session.Messages)>insightMaxMessages {session.Messages=session.Messages[len(session.Messages)-insightMaxMessages:]}
 ss=append([]model.InsightSession{session},ss...)
 if len(ss)>insightMaxSessions{ss=ss[:insightMaxSessions]}
 return writeInsightSessions(path,ss)
}
func (s *WorkbenchService) DeleteInsightSession(openID,id string)error{
 if !insightIDPattern.MatchString(id){return os.ErrNotExist}
 insightStoreMu.Lock();defer insightStoreMu.Unlock()
 path:=s.insightPath(openID)
 ss,err:=readInsightSessions(path);if err!=nil{return err}
 for i:=range ss {
  if ss[i].ID==id{return writeInsightSessions(path,append(ss[:i],ss[i+1:]...))}
 }
 return os.ErrNotExist
}
func NewInsightSession(title string)(model.InsightSession,error){
 var b [12]byte
 if _,err:=rand.Read(b[:]);err!=nil {return model.InsightSession{},err}
 now:=time.Now()
 return model.InsightSession{ID:"ins_"+hex.EncodeToString(b[:]),Title:insightSafeText(title,60),CreatedAt:now,UpdatedAt:now,Messages:[]model.InsightMessage{}},nil
}
func InsightTrimRunes(s string,n int)string{
 if utf8.RuneCountInString(s)<=n{return s}
 return string([]rune(s)[:n])
}
