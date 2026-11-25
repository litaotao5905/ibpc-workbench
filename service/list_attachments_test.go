package service

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func xlsxTestArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, value := range files {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractChatXLSXAttachment(t *testing.T) {
	data := xlsxTestArchive(t, map[string]string{
		"xl/sharedStrings.xml":      `<sst><si><t>负责人</t></si><si><r><t>延期</t></r><r><t>&amp;风险</t></r></si></sst>`,
		"xl/worksheets/sheet2.xml":  `<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c><c r="C1" t="inlineStr"><is><t>项目台账</t></is></c></row><row><c r="A2" t="s"><v>1</v></c><c r="C2"><f>1+2</f><v>3</v></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet10.xml": `<worksheet><sheetData><row><c r="A1" t="inlineStr"><is><r><t>待</t></r><r><t>办</t></r></is></c></row></sheetData></worksheet>`,
	})
	parts, summaries, err := ExtractChatAttachmentParts([]ListAttachment{{Name: "台账.xlsx", Data: data}})
	if err != nil {
		t.Fatal(err)
	}
	want := "工作表 2\nA1=负责人\tC1=项目台账\nA2=延期&风险\tC2=3\n\n工作表 10\nA1=待办"
	if len(parts) != 1 || parts[0].Type != "text" || !strings.Contains(parts[0].Text, want) ||
		len(summaries) != 1 || !strings.Contains(summaries[0], want) || strings.Contains(parts[0].Text, "1+2") {
		t.Fatalf("unexpected parsed workbook: %+v, %q", parts, summaries)
	}
}

func TestXLSXAttachmentTextTruncates(t *testing.T) {
	data := xlsxTestArchive(t, map[string]string{
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="inlineStr"><is><t>` + strings.Repeat("进度", maxDocumentText) + `</t></is></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml": `<worksheet><sheetData><row><c><v>981234</v></c></row></sheetData></worksheet>`,
	})
	text, err := xlsxAttachmentText(data)
	if err != nil || len(text) > maxDocumentText || len(text) < maxDocumentText-6 ||
		!utf8.ValidString(text) || strings.Contains(text, "981234") {
		t.Fatalf("invalid truncation: bytes=%d, error=%v", len(text), err)
	}
}

func TestXLSXAttachmentRejectsMalformedArchives(t *testing.T) {
	bomb := xlsxTestArchive(t, map[string]string{
		"xl/worksheets/sheet1.xml": strings.Repeat("x", maxXLSXXMLBytes+1),
	})
	valid := xlsxTestArchive(t, map[string]string{
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c><v>1</v></c></row></sheetData></worksheet>`,
	})
	badSharedIndex := xlsxTestArchive(t, map[string]string{
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>3</v></c></row></sheetData></worksheet>`,
	})
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"invalid ZIP", []byte("not a zip"), ".xlsx"},
		{"truncated ZIP", valid[:len(valid)-12], ".xlsx"},
		{"oversized XML", bomb, "超过 8 MB"},
		{"invalid shared string index", badSharedIndex, "共享字符串索引无效"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ExtractChatAttachmentParts([]ListAttachment{{Name: "report.xlsx", Data: tc.data}})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q parsing error, got %v", tc.want, err)
			}
		})
	}
}
