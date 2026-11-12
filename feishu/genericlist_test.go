package feishu

import "testing"

func TestParseBitableLinkAndFormat(t *testing.T) {
	l, err := ParseBitableLink("https://u0vocx8xrmg.feishu.cn/base/UDgwb8rnYaFc75sTsGTcRBKfnPb?table=tblQgr1L0PEBDs5o&view=vewX1")
	if err != nil || l.AppToken != "UDgwb8rnYaFc75sTsGTcRBKfnPb" || l.TableID != "tblQgr1L0PEBDs5o" || l.ViewID != "vewX1" {
		t.Fatalf("%v %+v", err, l)
	}
	l, err = ParseBitableLink("https://u0vocx8xrmg.feishu.cn/wiki/R9w0wenGNiEGbukBoo0cJQS6nhd?table=tblA")
	if err != nil || l.WikiNode != "R9w0wenGNiEGbukBoo0cJQS6nhd" || l.AppToken != "" {
		t.Fatalf("%v %+v", err, l)
	}
	if _, err := ParseBitableLink("https://u0vocx8xrmg.feishu.cn/docx/R9w0wenGNiEGbukBoo0cJQS6nhd"); err == nil {
		t.Fatal("docx 应报错")
	}
	cases := []struct {
		v    interface{}
		typ  int
		want string
	}{
		{[]interface{}{map[string]interface{}{"type": "text", "text": "ab"}, map[string]interface{}{"type": "text", "text": "c"}}, 1, "abc"},
		{[]interface{}{map[string]interface{}{"id": "ou_1", "name": "张三"}, map[string]interface{}{"id": "ou_2", "name": "李四"}}, 11, "张三、李四"},
		{[]interface{}{map[string]interface{}{"file_token": "x", "name": "a.pdf"}}, 17, "a.pdf"},
		{[]interface{}{map[string]interface{}{"record_ids": []interface{}{"r1"}, "text_arr": []interface{}{"甲", "乙"}}}, 18, "甲、乙"},
		{map[string]interface{}{"link": "https://a", "text": "官网"}, 15, "官网"},
		{true, 7, "是"},
		{float64(1735660800000), 5, "2025-01-01"},
		{map[string]interface{}{"type": 2, "value": []interface{}{float64(3)}}, 20, "3"},
		{[]interface{}{"A", "B"}, 4, "A、B"},
	}
	for i, c := range cases {
		if got := FormatCellValue(c.v, c.typ); got != c.want {
			t.Errorf("case %d: got %q want %q", i, got, c.want)
		}
	}
}
