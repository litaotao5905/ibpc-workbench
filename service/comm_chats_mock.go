package service

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
)

func replaceMockMsgID(content, id string) string { return strings.ReplaceAll(content, "%s", id) }

var mockCommFiles = map[string][]byte{
	"mock_preview": mockCommPNG(),
	"mock_schedule": mockCommOffice("xl/workbook.xml",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml", map[string]string{
			"xl/workbook.xml":            `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="交付排期" sheetId="1" r:id="rId1"/></sheets></workbook>`,
			"xl/_rels/workbook.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
			"xl/worksheets/sheet1.xml":   `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>交付联调完成</t></is></c></row></sheetData></worksheet>`,
		}),
	"mock_acceptance": mockCommOffice("word/document.xml",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml", map[string]string{
			"word/document.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>请核对交付验收清单。</w:t></w:r></w:p></w:body></w:document>`,
		}),
	"mock_record": mockCommPDF(),
}

func mockCommPNG() []byte {
	canvas := image.NewRGBA(image.Rect(0, 0, 320, 180))
	fill := func(rect image.Rectangle, c color.RGBA) {
		draw.Draw(canvas, rect, image.NewUniform(c), image.Point{}, draw.Src)
	}
	fill(canvas.Bounds(), color.RGBA{237, 243, 250, 255})
	fill(image.Rect(18, 16, 302, 164), color.RGBA{255, 255, 255, 255})
	fill(image.Rect(18, 16, 302, 40), color.RGBA{44, 89, 181, 255})
	for y := 56; y < 152; y += 24 {
		fill(image.Rect(36, y, 279, y+14), color.RGBA{232, 239, 247, 255})
		fill(image.Rect(247, y+3, 273, y+11), color.RGBA{84, 172, 131, 255})
	}
	var out bytes.Buffer
	_ = png.Encode(&out, canvas)
	return out.Bytes()
}

func mockCommOffice(main, contentType string, parts map[string]string) []byte {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	parts["[Content_Types].xml"] = fmt.Sprintf(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/%s" ContentType="%s"/></Types>`, main, contentType)
	if strings.HasPrefix(main, "xl/") {
		parts["[Content_Types].xml"] = strings.Replace(parts["[Content_Types].xml"], "</Types>", `<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`, 1)
	}
	parts["_rels/.rels"] = fmt.Sprintf(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="%s"/></Relationships>`, main)
	for name, part := range parts {
		w, _ := z.Create(name)
		_, _ = w.Write([]byte(part))
	}
	_ = z.Close()
	return out.Bytes()
}

func mockCommPDF() []byte {
	const page = "BT /F1 18 Tf 50 700 Td (Integration checks passed.) Tj ET\n"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(page), page),
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, obj := range objs {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return out.Bytes()
}
