package main

import (
	"regexp"
	"strings"
	"testing"
)

// 问题47：全局表单样式按 input 类型列选择器，漏掉的类型会落回浏览器默认样式（深色边框、高度不一）。
// 这里保证页面里每个 <input> 都写了 type，且文本类 type 都在 style.css 的「表单控件」选择器里。
var (
	inputTagRe  = regexp.MustCompile(`<input\b[^>]*>`)
	inputTypeRe = regexp.MustCompile(`\btype\s*=\s*"([^"]*)"`)
	quotedRe    = regexp.MustCompile(`'([a-z-]+)'`)
)

// 不走文本框样式的类型（各自有专门样式或不可见）
var nonTextInputTypes = map[string]bool{"checkbox": true, "radio": true, "hidden": true, "file": true, "range": true, "color": true}

func TestInputsHaveStyledType(t *testing.T) {
	css, err := webFS.ReadFile("web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	styled := map[string]bool{}
	for _, m := range regexp.MustCompile(`input\[type="([a-z-]+)"\]`).FindAllStringSubmatch(string(css), -1) {
		styled[m[1]] = true
	}
	if !strings.Contains(string(css), "input:not([type])") {
		t.Error("style.css 表单控件选择器缺少 input:not([type]) 兜底")
	}
	for _, name := range []string{"web/index.html", "web/login.html", "web/app.js", "web/mobile.js"} {
		b, err := webFS.ReadFile(name)
		if err != nil {
			continue
		}
		src := string(b)
		for _, loc := range inputTagRe.FindAllStringIndex(src, -1) {
			tag := src[loc[0]:loc[1]]
			line := strings.Count(src[:loc[0]], "\n") + 1
			m := inputTypeRe.FindStringSubmatch(tag)
			if m == nil {
				t.Errorf("%s:%d <input> 未写 type：%s", name, line, tag)
				continue
			}
			types := []string{m[1]}
			if strings.Contains(m[1], "${") { // 模板字符串里的 type，取其中的字面量
				types = types[:0]
				for _, q := range quotedRe.FindAllStringSubmatch(m[1], -1) {
					types = append(types, q[1])
				}
			}
			for _, ty := range types {
				if !nonTextInputTypes[ty] && !styled[ty] {
					t.Errorf("%s:%d <input type=%q> 不在 style.css 表单控件选择器里", name, line, ty)
				}
			}
		}
	}
}
