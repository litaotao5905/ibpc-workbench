package service

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// 个人提示词 / 个人 Skill（问题 46）：每人在每个项目、每个发起会话的位置（菜单）可配置自己的提示词，
// 未配置时沿用管理员在菜单管理里配的模板，再没有则用系统默认。变量只能引用该菜单已同步的多维表格字段与系统变量。

// 系统变量（与前端 renderPromptFromTemplate 的替换保持一致）
var (
	commonSystemVars = []string{"_清单名称", "_当前用户"}
	devSystemVars    = []string{"_编号", "_FS文档", "_轮次", "_前期会话", "_交接文档"}
)

const (
	maxPromptRunes    = 5000
	maxSkillsPerUser  = 30
	maxSkillFileBytes = 20 << 20
)

var promptVarRe = regexp.MustCompile(`\{([^{}\r\n]{1,60})\}`)

// ErrPromptMenuNotFound 菜单不存在或不允许发起会话
var ErrPromptMenuNotFound = errors.New("菜单不存在或未开启发起会话")

// PromptMenu 「我的提示词」左侧的一个发起位置
type PromptMenu struct {
	MenuID        string   `json:"menu_id"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind,omitempty"` // development / list / general
	AdminTemplate string   `json:"admin_template,omitempty"`
	MyTemplate    string   `json:"my_template,omitempty"`
	SkillIDs      []string `json:"skill_ids,omitempty"`
	FieldVars     []string `json:"field_vars"`  // 该菜单多维表格字段（已同步的）
	SystemVars    []string `json:"system_vars"` // 系统变量
	UpdatedAt     string   `json:"updated_at,omitempty"`
}

// TemplateVars 模板里引用的变量名（去重，按出现顺序）
func TemplateVars(tpl string) []string {
	var out []string
	for _, m := range promptVarRe.FindAllStringSubmatch(tpl, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// ValidateTemplate 模板里的变量都必须在可用变量里；返回不认识的变量
func ValidateTemplate(tpl string, allowed []string) error {
	if n := len([]rune(tpl)); n > maxPromptRunes {
		return fmt.Errorf("提示词不能超过 %d 字（当前 %d 字）", maxPromptRunes, n)
	}
	var bad []string
	for _, v := range TemplateVars(tpl) {
		if !slices.Contains(allowed, v) {
			bad = append(bad, "{"+v+"}")
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("以下变量在该菜单的多维表格里不存在，无法使用：%s", strings.Join(bad, "、"))
	}
	return nil
}

// promptMenuDefs 可发起会话的菜单（含开发清单）+ 通用协同
func (s *WorkbenchService) promptMenus() []PromptMenu {
	var out []PromptMenu
	for _, d := range s.store.ListListDefs() {
		if d == nil || !d.AllowDispatch {
			continue
		}
		m := PromptMenu{MenuID: d.ID, Name: d.Name, Kind: "list", AdminTemplate: d.PromptTemplate,
			SystemVars: slices.Clone(commonSystemVars), FieldVars: []string{}}
		if d.Kind == model.ListKindDevelopment {
			m.Kind = model.ListKindDevelopment
			m.SystemVars = append(m.SystemVars, devSystemVars...)
			for _, f := range s.GetBitableFields() {
				if f.FieldName != "" && !slices.Contains(m.FieldVars, f.FieldName) {
					m.FieldVars = append(m.FieldVars, f.FieldName)
				}
			}
		} else if c := s.store.GetListCache(d.ID); c != nil {
			for _, f := range c.Fields {
				if f.Name != "" && !slices.Contains(m.FieldVars, f.Name) {
					m.FieldVars = append(m.FieldVars, f.Name)
				}
			}
		}
		out = append(out, m)
	}
	out = append(out, PromptMenu{MenuID: model.GeneralPromptMenuID, Name: "通用协同（不选条目）", Kind: "general",
		SystemVars: []string{"_当前用户"}, FieldVars: []string{}})
	return out
}

func (m PromptMenu) allowedVars() []string { return append(slices.Clone(m.FieldVars), m.SystemVars...) }

// PromptMenus 本项目可发起会话的位置，带管理员模板与本人模板
func (s *WorkbenchService) PromptMenus(actor Actor) ([]PromptMenu, error) {
	if err := s.requireActor(actor); err != nil {
		return nil, err
	}
	mine := s.store.GetPersonalPrompts(actor.OpenID)
	menus := s.promptMenus()
	for i := range menus {
		if p := mine[menus[i].MenuID]; p != nil {
			menus[i].MyTemplate = p.Template
			menus[i].SkillIDs = p.SkillIDs
			menus[i].UpdatedAt = p.UpdatedAt.Format(time.RFC3339)
		}
	}
	return menus, nil
}

func (s *WorkbenchService) findPromptMenu(id string) (PromptMenu, bool) {
	for _, m := range s.promptMenus() {
		if m.MenuID == id {
			return m, true
		}
	}
	return PromptMenu{}, false
}

// SavePersonalPrompt 保存本人在某菜单的提示词与默认 Skill；模板为空=恢复默认（沿用管理员模板）
func (s *WorkbenchService) SavePersonalPrompt(actor Actor, menuID, tpl string, skillIDs []string) error {
	if err := s.requireActor(actor); err != nil {
		return err
	}
	m, ok := s.findPromptMenu(strings.TrimSpace(menuID))
	if !ok {
		return ErrPromptMenuNotFound
	}
	tpl = strings.TrimSpace(tpl)
	if err := ValidateTemplate(tpl, m.allowedVars()); err != nil {
		return err
	}
	var ids []string
	for _, sk := range s.store.GetPersonalSkills(actor.OpenID) {
		if slices.Contains(skillIDs, sk.ID) {
			ids = append(ids, sk.ID)
		}
	}
	return s.store.SavePersonalPrompt(actor.OpenID, m.MenuID, &model.PersonalPrompt{
		MenuID: m.MenuID, Template: tpl, SkillIDs: ids, UpdatedAt: time.Now()})
}

// SetListPromptTemplate 管理员设置菜单的默认提示词（开发清单也可设；其余清单在编辑表单里同样可改）
func (s *WorkbenchService) SetListPromptTemplate(id, tpl string) (*model.ListDef, error) {
	m, ok := s.findPromptMenu(strings.TrimSpace(id))
	if !ok || m.Kind == "general" {
		return nil, ErrPromptMenuNotFound
	}
	tpl = strings.TrimSpace(tpl)
	if err := ValidateTemplate(tpl, m.allowedVars()); err != nil {
		return nil, err
	}
	return s.store.UpdateListDef(m.MenuID, func(d *model.ListDef) { d.PromptTemplate = tpl })
}

// ListPersonalSkills 本人在本项目上传的 Skill
func (s *WorkbenchService) ListPersonalSkills(actor Actor) ([]model.PersonalSkill, error) {
	if err := s.requireActor(actor); err != nil {
		return nil, err
	}
	list := s.store.GetPersonalSkills(actor.OpenID)
	if list == nil {
		list = []model.PersonalSkill{}
	}
	return list, nil
}

// AddPersonalSkill 上传一个 Skill 附件到本人云盘（「呆呆鸟附件缓存」文件夹）并登记
func (s *WorkbenchService) AddPersonalSkill(actor Actor, name string, f UploadFile) (*model.PersonalSkill, error) {
	if err := s.requireActor(actor); err != nil {
		return nil, err
	}
	f.Name = filepath.Base(strings.TrimSpace(f.Name))
	if f.Name == "" || f.Name == "." || len(f.Data) == 0 {
		return nil, fmt.Errorf("请选择要上传的 Skill 文件")
	}
	if len(f.Data) > maxSkillFileBytes {
		return nil, fmt.Errorf("Skill 文件不能超过 20MB")
	}
	list := s.store.GetPersonalSkills(actor.OpenID)
	if len(list) >= maxSkillsPerUser {
		return nil, fmt.Errorf("每个项目最多上传 %d 个 Skill，请先删除不用的", maxSkillsPerUser)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = strings.TrimSuffix(f.Name, filepath.Ext(f.Name))
	}
	if len([]rune(name)) > 40 {
		return nil, fmt.Errorf("Skill 名称不能超过 40 字")
	}
	sk := model.PersonalSkill{ID: fmt.Sprintf("sk_%d", time.Now().UnixNano()), Name: name, FileName: f.Name,
		Size: len(f.Data), UploadedAt: time.Now()}
	snap := s.cfg.Snapshot()
	if isOffline(&snap) {
		sk.Mock = true
	} else {
		url, err := s.uploadToDriveCache(actor.OpenID, f)
		if err != nil {
			return nil, fmt.Errorf("上传到你的飞书云盘失败: %w", err)
		}
		sk.URL = url
	}
	if err := s.store.SavePersonalSkills(actor.OpenID, append(list, sk)); err != nil {
		return nil, err
	}
	return &sk, nil
}

// DeletePersonalSkill 删除登记（云盘里的文件保留，由本人自行清理），同时从各菜单的默认 Skill 里去掉
func (s *WorkbenchService) DeletePersonalSkill(actor Actor, id string) error {
	if err := s.requireActor(actor); err != nil {
		return err
	}
	list := s.store.GetPersonalSkills(actor.OpenID)
	idx := slices.IndexFunc(list, func(sk model.PersonalSkill) bool { return sk.ID == id })
	if idx < 0 {
		return fmt.Errorf("Skill 不存在")
	}
	if err := s.store.SavePersonalSkills(actor.OpenID, slices.Delete(list, idx, idx+1)); err != nil {
		return err
	}
	for menuID, p := range s.store.GetPersonalPrompts(actor.OpenID) {
		if slices.Contains(p.SkillIDs, id) {
			p.SkillIDs = slices.DeleteFunc(p.SkillIDs, func(x string) bool { return x == id })
			if err := s.store.SavePersonalPrompt(actor.OpenID, menuID, p); err != nil {
				return err
			}
		}
	}
	return nil
}

// appendSkillLines 发起会话时把勾选的 Skill 链接追加到首条指令末尾（只认本人在本项目登记过的 Skill）
func (s *WorkbenchService) appendSkillLines(actor Actor, prompt string, ids []string) string {
	if len(ids) == 0 {
		return prompt
	}
	var lines []string
	for _, sk := range s.store.GetPersonalSkills(actor.OpenID) {
		if !slices.Contains(ids, sk.ID) {
			continue
		}
		if sk.URL != "" {
			lines = append(lines, fmt.Sprintf("- %s：%s", sk.Name, sk.URL))
		} else {
			lines = append(lines, fmt.Sprintf("- %s（%s，离线模式未上传）", sk.Name, sk.FileName))
		}
	}
	if len(lines) == 0 {
		return prompt
	}
	block := "参考 Skill（请先阅读并按其中要求执行）：\n" + strings.Join(lines, "\n")
	if strings.TrimSpace(prompt) == "" {
		return block
	}
	return strings.TrimRight(prompt, "\n") + "\n\n" + block
}

// CopyDevProfile 把本人在 from 项目生效的开发机与 Git（含密码/私钥/Token）整体复制到 to 项目。
// 默认项目写入个人默认画像，其他项目写入项目画像。须在根服务上调用；访问权限由调用方校验。
func (s *WorkbenchService) CopyDevProfile(actor Actor, fromID, toID string) (model.DeveloperProfile, error) {
	if err := s.requireActor(actor); err != nil {
		return model.DeveloperProfile{}, err
	}
	norm := func(id string) string {
		if id = strings.TrimSpace(id); id == "" {
			return "default"
		}
		return id
	}
	fromID, toID = norm(fromID), norm(toID)
	if fromID == toID {
		return model.DeveloperProfile{}, fmt.Errorf("来源项目与目标项目相同")
	}
	src, _, err := s.ProjectService(fromID)
	if err != nil {
		return model.DeveloperProfile{}, err
	}
	dst, _, err := s.ProjectService(toID)
	if err != nil {
		return model.DeveloperProfile{}, err
	}
	p := src.EffectiveDevProfile(actor.OpenID)
	if strings.TrimSpace(p.Server.Host) == "" && len(p.Repos) == 0 {
		return model.DeveloperProfile{}, fmt.Errorf("来源项目还没有配置开发机与 Git")
	}
	p.FeishuOpenID = actor.OpenID
	p.Repos = slices.Clone(p.Repos)
	if toID == "default" {
		// 默认项目页编辑的是个人默认画像；清掉根库里残留的「本项目覆盖」，否则复制过来的值会被它盖住
		if err = s.accountStore.SaveDevProfile(actor.OpenID, &p); err == nil && s.store.GetProjectDevProfile(actor.OpenID) != nil {
			err = s.store.SaveProjectDevProfile(actor.OpenID, nil)
		}
	} else {
		err = dst.store.SaveProjectDevProfile(actor.OpenID, &p)
	}
	if err != nil {
		return model.DeveloperProfile{}, fmt.Errorf("复制开发机与 Git 失败: %w", err)
	}
	return p, nil
}
