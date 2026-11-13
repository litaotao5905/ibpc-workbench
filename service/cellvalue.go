package service

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// 清单单元格取值转换（通用清单编辑记录用）
var (
	ErrCellNotEditable = errors.New("该字段不可编辑")
	ErrCellForbidden   = errors.New("没有修改该条目的权限")

	cellTZ = time.FixedZone("CST", 8*3600)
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
	}
	return ""
}

// convertCellValue 把页面传来的字符串转成本地值与回写值；空串=清空（文本清空为空字符串）
func convertCellValue(f model.BitableField, raw string) (local, remote interface{}, err error) {
	switch cellKind(f) {
	case "text":
		return raw, raw, nil
	case "number":
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil, nil
		}
		n, e := strconv.ParseFloat(raw, 64)
		if e != nil {
			return nil, nil, fmt.Errorf("【%s】需要填写数字", f.FieldName)
		}
		return n, n, nil
	case "date":
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil, nil
		}
		t, e := time.ParseInLocation("2006-01-02", raw, cellTZ)
		if e != nil {
			return nil, nil, fmt.Errorf("【%s】日期格式应为 YYYY-MM-DD", f.FieldName)
		}
		ms := t.UnixMilli()
		return ms, ms, nil
	case "select":
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil, nil
		}
		for _, o := range f.Options {
			if o == raw {
				return raw, raw, nil
			}
		}
		return nil, nil, fmt.Errorf("【%s】没有「%s」这个选项（工作台不会新增选项）", f.FieldName, raw)
	}
	return nil, nil, ErrCellNotEditable
}
