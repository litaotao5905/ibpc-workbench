package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// 清单单元格取值转换（通用清单编辑记录用）
var (
	ErrCellNotEditable = errors.New("该字段不可编辑")
	ErrCellForbidden   = errors.New("没有修改该条目的权限")

	cellTZ        = time.FixedZone("CST", 8*3600)
	openIDPattern = regexp.MustCompile(`^ou_[A-Za-z0-9_-]{6,}$`)
)

func cellKind(f model.BitableField) string {
	switch f.Type {
	case 1:
		return "text"
	case 2:
		return "number"
	case 3:
		return "select"
	case 5:
		return "date"
	case 11:
		return "user"
	}
	switch f.UIType {
	case "Text":
		return "text"
	case "Number":
		return "number"
	case "SingleSelect":
		return "select"
	case "DateTime":
		return "date"
	case "User":
		return "user"
	}
	return ""
}

// convertCellValue 把页面传来的字符串转成本地值与回写值；空串=清空（文本清空为空字符串）
func convertCellValue(f model.BitableField, raw string) (local, remote interface{}, err error) {
	local, remote, _, err = convertCellValueWithDir(f, raw, nil)
	return local, remote, err
}

func convertCellValueWithDir(f model.BitableField, raw string, dir map[string]model.PersonOption) (local, remote interface{}, userIDs []string, err error) {
	switch cellKind(f) {
	case "text":
		return raw, raw, nil, nil
	case "number":
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil, nil, nil
		}
		n, e := strconv.ParseFloat(raw, 64)
		if e != nil {
			return nil, nil, nil, fmt.Errorf("【%s】需要填写数字", f.FieldName)
		}
		return n, n, nil, nil
	case "date":
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil, nil, nil
		}
		t, e := time.ParseInLocation("2006-01-02", raw, cellTZ)
		if e != nil {
			return nil, nil, nil, fmt.Errorf("【%s】日期格式应为 YYYY-MM-DD", f.FieldName)
		}
		ms := t.UnixMilli()
		return ms, ms, nil, nil
	case "select":
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil, nil, nil
		}
		for _, o := range f.Options {
			if o == raw {
				return raw, raw, nil, nil
			}
		}
		return nil, nil, nil, fmt.Errorf("【%s】没有「%s」这个选项（工作台不会新增选项）", f.FieldName, raw)
	case "user":
		return convertUserCellValue(f, raw, dir)
	}
	return nil, nil, nil, ErrCellNotEditable
}

func convertUserCellValue(f model.BitableField, raw string, dir map[string]model.PersonOption) (local, remote interface{}, userIDs []string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil, nil, nil
	}

	type userPick struct {
		ID     string `json:"id"`
		OpenID string `json:"open_id"`
		Name   string `json:"name"`
	}
	var resolved []model.PersonOption
	seen := map[string]bool{}
	appendPick := func(id, name string) {
		id = strings.TrimSpace(id)
		name = strings.TrimSpace(name)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		if opt, ok := dir[id]; ok && opt.Name != "" {
			if name == "" {
				name = opt.Name
			}
		}
		if name == "" {
			name = id
		}
		resolved = append(resolved, model.PersonOption{OpenID: id, Name: name})
	}

	resolveToken := func(token string) error {
		token = strings.TrimSpace(token)
		if token == "" {
			return nil
		}
		if opt, ok := dir[token]; ok && opt.OpenID != "" {
			appendPick(opt.OpenID, opt.Name)
			return nil
		}
		if openIDPattern.MatchString(token) {
			appendPick(token, "")
			return nil
		}
		var matches []model.PersonOption
		for _, opt := range dir {
			if strings.EqualFold(strings.TrimSpace(opt.Name), token) ||
				(opt.EnName != "" && strings.EqualFold(strings.TrimSpace(opt.EnName), token)) ||
				(opt.Email != "" && strings.EqualFold(strings.TrimSpace(opt.Email), token)) {
				matches = append(matches, opt)
			}
		}
		if len(matches) == 1 {
			appendPick(matches[0].OpenID, matches[0].Name)
			return nil
		}
		if len(matches) > 1 {
			return fmt.Errorf("【%s】存在多个同名人员「%s」，请从搜索列表选择", f.FieldName, token)
		}
		return fmt.Errorf("【%s】未找到人员「%s」，请从搜索列表选择", f.FieldName, token)
	}

	if strings.HasPrefix(raw, "[") {
		var items []userPick
		if jsonErr := json.Unmarshal([]byte(raw), &items); jsonErr == nil {
			for _, it := range items {
				id := strings.TrimSpace(it.ID)
				if id == "" {
					id = strings.TrimSpace(it.OpenID)
				}
				if id != "" {
					appendPick(id, it.Name)
					continue
				}
				if it.Name != "" {
					if e := resolveToken(it.Name); e != nil {
						return nil, nil, nil, e
					}
				}
			}
		} else {
			var strIDs []string
			if jsonErr2 := json.Unmarshal([]byte(raw), &strIDs); jsonErr2 != nil {
				return nil, nil, nil, fmt.Errorf("【%s】人员参数格式无效", f.FieldName)
			}
			for _, s := range strIDs {
				if e := resolveToken(s); e != nil {
					return nil, nil, nil, e
				}
			}
		}
	} else {
		replacer := strings.NewReplacer("、", ",", "，", ",", ";", ",", "；", ",")
		for _, part := range strings.Split(replacer.Replace(raw), ",") {
			if e := resolveToken(part); e != nil {
				return nil, nil, nil, e
			}
		}
	}

	if len(resolved) == 0 {
		return "", nil, nil, nil
	}
	if f.Multiple != nil && !*f.Multiple && len(resolved) > 1 {
		return nil, nil, nil, fmt.Errorf("【%s】为单选人员字段，只能选择 1 人", f.FieldName)
	}

	remoteArr := make([]map[string]string, 0, len(resolved))
	names := make([]string, 0, len(resolved))
	ids := make([]string, 0, len(resolved))
	for _, it := range resolved {
		remoteArr = append(remoteArr, map[string]string{"id": it.OpenID})
		names = append(names, it.Name)
		ids = append(ids, it.OpenID)
	}
	return strings.Join(names, "、"), remoteArr, ids, nil
}
