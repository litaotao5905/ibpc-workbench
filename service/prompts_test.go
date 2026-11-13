package service

import (
	"strings"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestPrompts_ValidateTemplate(t *testing.T) {
	if err := ValidateTemplate("【{_清单名称}】{标题}\n请处理", []string{"标题", "_清单名称"}); err != nil {
		t.Fatalf("合法模板不应报错: %v", err)
	}
	err := ValidateTemplate("{标题} {不存在的字段}", []string{"标题"})
	if err == nil || !strings.Contains(err.Error(), "{不存在的字段}") {
		t.Fatalf("应指出非法变量: %v", err)
	}
	if err := ValidateTemplate(strings.Repeat("字", maxPromptRunes+1), nil); err == nil {
		t.Fatal("超长应报错")
	}
}

func TestPrompts_PersonalTemplateAndSkills(t *testing.T) {
	svc, _ := newMockService(t)
	actor := Actor{OpenID: model.SeedAdminOpenID, Name: "admin"}
	other := Actor{OpenID: "ou_other", Name: "other"}
	svc.listFetchFn = func(def model.ListDef, openID string) ([]model.ListField, []model.ListRecord, error) {
		return []model.ListField{{Name: "标题", Type: 1}, {Name: "说明", Type: 1}}, nil, nil
	}
	d, err := svc.CreateList(actor, ListDefInput{Name: "问题清单", URL: "https://x.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb?table=tblQgr1L0PEBDs5o"})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitListSync(d.ID, 5*time.Second)

	menus, err := svc.PromptMenus(actor)
	if err != nil {
		t.Fatal(err)
	}
	var found, general bool
	for _, m := range menus {
		if m.MenuID == d.ID {
			found = len(m.FieldVars) == 2
		}
		general = general || m.MenuID == model.GeneralPromptMenuID
	}
	if !found || !general {
		t.Fatalf("菜单列表应含清单（带字段变量）与通用协同: %+v", menus)
	}

	if err := svc.SavePersonalPrompt(actor, d.ID, "{标题} {不存在}", nil); err == nil {
		t.Fatal("未配置的变量应拒绝保存")
	}
	if err := svc.SavePersonalPrompt(actor, "nope", "x", nil); err != ErrPromptMenuNotFound {
		t.Fatalf("不存在的菜单: %v", err)
	}

	sk, err := svc.AddPersonalSkill(actor, "", UploadFile{Name: "review.md", Data: []byte("# skill")})
	if err != nil {
		t.Fatal(err)
	}
	if sk.Name != "review" || !sk.Mock {
		t.Fatalf("离线模式 Skill 登记不对: %+v", sk)
	}
	if err := svc.SavePersonalPrompt(actor, d.ID, "【{_清单名称}】{标题}", []string{sk.ID, "sk_not_mine"}); err != nil {
		t.Fatal(err)
	}
	menus, _ = svc.PromptMenus(actor)
	for _, m := range menus {
		if m.MenuID == d.ID && (m.MyTemplate != "【{_清单名称}】{标题}" || len(m.SkillIDs) != 1 || m.SkillIDs[0] != sk.ID) {
			t.Fatalf("个人模板/默认 Skill 保存不对: %+v", m)
		}
	}
	// 别人看不到我的模板与 Skill
	om, _ := svc.PromptMenus(other)
	for _, m := range om {
		if m.MyTemplate != "" || len(m.SkillIDs) != 0 {
			t.Fatalf("不应看到他人的配置: %+v", m)
		}
	}
	if got := svc.appendSkillLines(other, "hi", []string{sk.ID}); got != "hi" {
		t.Fatalf("他人的 Skill 不应被追加: %q", got)
	}
	got := svc.appendSkillLines(actor, "请处理", []string{sk.ID})
	if !strings.HasPrefix(got, "请处理\n\n参考 Skill") || !strings.Contains(got, "review") {
		t.Fatalf("Skill 追加不对: %q", got)
	}

	// 删除 Skill 后从默认 Skill 里去掉；模板为空=恢复默认
	if err := svc.DeletePersonalSkill(actor, sk.ID); err != nil {
		t.Fatal(err)
	}
	menus, _ = svc.PromptMenus(actor)
	for _, m := range menus {
		if m.MenuID == d.ID && len(m.SkillIDs) != 0 {
			t.Fatalf("删除 Skill 后应从默认 Skill 去掉: %+v", m)
		}
	}
	if err := svc.SavePersonalPrompt(actor, d.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	menus, _ = svc.PromptMenus(actor)
	for _, m := range menus {
		if m.MenuID == d.ID && m.MyTemplate != "" {
			t.Fatalf("恢复默认后不应再有个人模板: %+v", m)
		}
	}

	// 管理员模板同样校验变量
	if _, err := svc.SetListPromptTemplate(d.ID, "{不存在}"); err == nil {
		t.Fatal("管理员模板也应校验变量")
	}
	if def, err := svc.SetListPromptTemplate(d.ID, "{说明}"); err != nil || def.PromptTemplate != "{说明}" {
		t.Fatalf("管理员模板保存失败: %v %+v", err, def)
	}
	if _, err := svc.SetListPromptTemplate(model.GeneralPromptMenuID, "x"); err != ErrPromptMenuNotFound {
		t.Fatalf("通用协同没有管理员模板: %v", err)
	}
}
