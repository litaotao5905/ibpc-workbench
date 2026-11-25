package service

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ibpc-workbench/model"
)

const (
	MaxListAttachments     = 5
	MaxListAttachmentBytes = 20 << 20
	maxDocumentText        = 24000
	maxXLSXXMLBytes        = 8 << 20
	maxXLSXTotalXMLBytes   = 32 << 20
)

type ListAttachment struct {
	Name string
	Data []byte
}

func validateListAttachments(files []ListAttachment) error {
	if len(files) > MaxListAttachments {
		return fmt.Errorf("%w：最多添加 5 个附件", ErrListRecordInput)
	}
	total := 0
	for _, f := range files {
		total += len(f.Data)
		if len(f.Data) == 0 || total > MaxListAttachmentBytes || strings.TrimSpace(f.Name) == "" {
			return fmt.Errorf("%w：附件必须有文件名和内容，合计不能超过 20 MB", ErrListRecordInput)
		}
	}
	return nil
}

// ChatMessageWithAttachments uses the same bounded file readers for AI-assisted forms and configuration.
func ChatMessageWithAttachments(text string, files []ListAttachment) (ChatMessage, error) {
	if err := validateListAttachments(files); err != nil {
		return ChatMessage{}, err
	}
	var parts ChatAttachmentParts
	for _, file := range files {
		part, err := listAttachmentContext(file)
		if err != nil {
			return ChatMessage{}, err
		}
		parts = append(parts, part)
	}
	return parts.UserMessage(text), nil
}

// ChatAttachmentParts holds ephemeral content for a multimodal user message.
type ChatAttachmentParts []chatContentPart

func (parts ChatAttachmentParts) UserMessage(text string) ChatMessage {
	message := ChatMessage{Role: "user", Content: text}
	if len(parts) > 0 {
		message.Parts = append([]chatContentPart{{Type: "text", Text: text}}, parts...)
	}
	return message
}

// ExtractChatAttachmentParts returns model-ready content and a bounded text reference per file.
// PDFs with extractable text use the same in-memory reader as project background documents.
func ExtractChatAttachmentParts(files []ListAttachment) (ChatAttachmentParts, []string, error) {
	if err := validateListAttachments(files); err != nil {
		return nil, nil, err
	}
	var parts ChatAttachmentParts
	var references []string
	for _, file := range files {
		if http.DetectContentType(file.Data) == "application/pdf" {
			if text, err := backgroundPDFText(file.Data); err == nil {
				part := listTextAttachmentContext(file.Name, text)
				parts = append(parts, part)
				references = append(references, attachmentTextPrefix(part.Text, 1000))
				continue
			}
		}
		part, err := listAttachmentContext(file)
		if err != nil {
			return nil, nil, err
		}
		parts = append(parts, part)
		if part.Type == "text" {
			references = append(references, attachmentTextPrefix(part.Text, 1000))
		} else {
			references = append(references, fmt.Sprintf("附件 %q", attachmentTextPrefix(file.Name, 240)))
		}
	}
	return parts, references, nil
}

func attachmentTextPrefix(text string, limit int) string {
	return strings.ToValidUTF8(text[:min(len(text), limit)], "")
}

type listAttachmentUpload struct {
	at      time.Time
	column  string
	digests [][sha256.Size]byte
	names   []string
	tokens  []string
}

// listAttachmentValues reuses file tokens for retries of the same Feishu record request.
func (s *WorkbenchService) listAttachmentValues(def *model.ListDef, clientToken, column string, files []ListAttachment) ([]map[string]string, []string, error) {
	key := s.actorOpenID + "\x00" + def.AppToken + "\x00" + def.TableID + "\x00" + clientToken
	now := time.Now()
	if s.listAttachmentUploads == nil {
		s.listAttachmentUploads = make(map[string]*listAttachmentUpload)
	}
	var oldest string
	for id, upload := range s.listAttachmentUploads {
		if now.Sub(upload.at) > 30*time.Minute {
			delete(s.listAttachmentUploads, id)
		} else if oldest == "" || upload.at.Before(s.listAttachmentUploads[oldest].at) {
			oldest = id
		}
	}
	entry := s.listAttachmentUploads[key]
	if entry == nil {
		if len(s.listAttachmentUploads) >= 128 {
			delete(s.listAttachmentUploads, oldest)
		}
		entry = &listAttachmentUpload{at: now, column: column,
			digests: make([][sha256.Size]byte, len(files)), names: make([]string, len(files)), tokens: make([]string, len(files))}
		for i, f := range files {
			entry.digests[i], entry.names[i] = sha256.Sum256(f.Data), f.Name
		}
		s.listAttachmentUploads[key] = entry
	} else {
		if entry.column != column || len(entry.digests) != len(files) {
			return nil, nil, fmt.Errorf("%w：附件已更改，请重新提交表单", ErrListRecordInput)
		}
		for i, f := range files {
			if f.Name != entry.names[i] || sha256.Sum256(f.Data) != entry.digests[i] {
				return nil, nil, fmt.Errorf("%w：附件已更改，请重新提交表单", ErrListRecordInput)
			}
		}
	}
	values := make([]map[string]string, 0, len(files))
	for i, f := range files {
		if entry.tokens[i] == "" {
			token, err := s.bitableService.UploadBitableAttachment(def.AppToken, f.Name, f.Data, listImageMIME(f.Data) != "")
			if err != nil {
				return nil, nil, fmt.Errorf("上传附件 %s：%w", f.Name, err)
			}
			entry.tokens[i] = token
		}
		values = append(values, map[string]string{"file_token": entry.tokens[i]})
	}
	return values, entry.names, nil
}

func listAttachmentColumn(fields []model.ListField, requested string, imagesOnly bool) (string, error) {
	var first, preferred string
	for _, f := range fields {
		if f.ReadOnly || (f.Type != 17 && f.UIType != "Attachment") {
			continue
		}
		if f.Name == requested {
			return f.Name, nil
		}
		if first == "" {
			first = f.Name
		}
		if imagesOnly && strings.Contains(f.Name, "截图") {
			preferred = f.Name
		}
	}
	if requested == "" {
		if preferred != "" {
			return preferred, nil
		}
		if first != "" {
			return first, nil
		}
	}
	return "", fmt.Errorf("%w：请选择可写的截图或附件字段", ErrListRecordInput)
}

func listImageMIME(data []byte) string {
	mime := http.DetectContentType(data)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mime
	default:
		return ""
	}
}

func listAttachmentContext(f ListAttachment) (chatContentPart, error) {
	name := f.Name
	data := f.Data
	if mime := listImageMIME(data); mime != "" {
		return chatContentPart{Type: "image_url", ImageURL: &chatImageURL{URL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)}}, nil
	}
	if http.DetectContentType(data) == "application/pdf" {
		return chatContentPart{Type: "file", File: &chatInputFile{Filename: name,
			FileData: "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(data)}}, nil
	}
	var text string
	switch strings.ToLower(filepath.Ext(name)) {
	case ".docx":
		var err error
		text, err = docxAttachmentText(data)
		if err != nil {
			return chatContentPart{}, fmt.Errorf("%w：无法读取 %s 的文档文本", ErrListRecordInput, name)
		}
	case ".xlsx":
		var err error
		text, err = xlsxAttachmentText(data)
		if err != nil {
			return chatContentPart{}, fmt.Errorf("%w：无法读取 %s 的 .xlsx 表格：%v", ErrListRecordInput, name, err)
		}
	case ".txt", ".text", ".md", ".markdown", ".csv", ".tsv", ".log", ".json", ".xml", ".yaml", ".yml":
		if utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
			text = attachmentTextPrefix(string(data[:min(len(data), maxDocumentText)]), maxDocumentText)
		}
	}
	if strings.TrimSpace(text) == "" {
		return chatContentPart{}, fmt.Errorf("%w：无法识别 %s 的内容，支持 PNG、JPEG、GIF、WebP、PDF、DOCX、.xlsx 和 UTF-8 文本", ErrListRecordInput, name)
	}
	return listTextAttachmentContext(name, text), nil
}

func listTextAttachmentContext(name, text string) chatContentPart {
	return chatContentPart{Type: "text", Text: fmt.Sprintf("附件 %q 的内容：\n%s", name, text)}
}

type xlsxString struct {
	Text string   `xml:"t"`
	Runs []string `xml:"r>t"`
}

func (s xlsxString) text() string { return s.Text + strings.Join(s.Runs, "") }

func xlsxAttachmentText(data []byte) (string, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	var shared *zip.File
	sheets := make(map[int]*zip.File)
	var total uint64
	for _, file := range archive.File {
		if file.Name == "xl/sharedStrings.xml" {
			if shared != nil {
				return "", fmt.Errorf("共享字符串文件重复")
			}
			shared = file
		} else {
			name, ok := strings.CutPrefix(file.Name, "xl/worksheets/sheet")
			if !ok || !strings.HasSuffix(name, ".xml") {
				continue
			}
			index, err := strconv.Atoi(strings.TrimSuffix(name, ".xml"))
			if err != nil || index < 1 {
				continue
			}
			if sheets[index] != nil {
				return "", fmt.Errorf("工作表文件重复")
			}
			sheets[index] = file
		}
		if file.UncompressedSize64 > maxXLSXXMLBytes {
			return "", fmt.Errorf("单个表格 XML 超过 8 MB")
		}
		total += file.UncompressedSize64
		if total > maxXLSXTotalXMLBytes {
			return "", fmt.Errorf("表格 XML 合计超过 32 MB")
		}
	}
	if len(sheets) == 0 {
		return "", fmt.Errorf("没有可读取的工作表")
	}

	var sharedStrings []string
	if shared != nil {
		if err := scanXLSXXML(shared, func(decoder *xml.Decoder, token xml.Token) error {
			if tag, ok := token.(xml.StartElement); ok && tag.Name.Local == "si" {
				var value xlsxString
				if err := decoder.DecodeElement(&value, &tag); err != nil {
					return err
				}
				sharedStrings = append(sharedStrings, value.text())
			}
			return nil
		}, nil); err != nil {
			return "", err
		}
	}

	order := make([]int, 0, len(sheets))
	for index := range sheets {
		order = append(order, index)
	}
	slices.Sort(order)
	var text strings.Builder
	write := func(value string) {
		text.WriteString(attachmentTextPrefix(value, maxDocumentText-text.Len()))
	}
	full := func() bool { return text.Len() >= maxDocumentText-3 } // leave room for a complete UTF-8 rune
	hasValue := false
	for _, index := range order {
		write(fmt.Sprintf("\n工作表 %d\n", index))
		hasCell := false
		err := scanXLSXXML(sheets[index], func(decoder *xml.Decoder, token xml.Token) error {
			switch tag := token.(type) {
			case xml.StartElement:
				if tag.Name.Local != "c" {
					return nil
				}
				var cell struct {
					Ref    string     `xml:"r,attr"`
					Type   string     `xml:"t,attr"`
					Value  string     `xml:"v"`
					Inline xlsxString `xml:"is"`
				}
				if err := decoder.DecodeElement(&cell, &tag); err != nil {
					return err
				}
				value := cell.Value
				switch cell.Type {
				case "inlineStr":
					value = cell.Inline.text()
				case "s":
					i, err := strconv.Atoi(strings.TrimSpace(value))
					if err != nil || i < 0 || i >= len(sharedStrings) {
						return fmt.Errorf("共享字符串索引无效")
					}
					value = sharedStrings[i]
				}
				if strings.TrimSpace(value) != "" {
					if hasCell {
						write("\t")
					}
					if cell.Ref != "" {
						write(cell.Ref)
						write("=")
					}
					write(value)
					hasCell, hasValue = true, true
				}
			case xml.EndElement:
				if tag.Name.Local == "row" && hasCell {
					write("\n")
					hasCell = false
				}
			}
			return nil
		}, full)
		if err != nil {
			return "", err
		}
		if full() {
			break
		}
	}
	if !hasValue {
		return "", nil
	}
	return strings.TrimSpace(text.String()), nil
}

func scanXLSXXML(file *zip.File, visit func(*xml.Decoder, xml.Token) error, stop func() bool) error {
	r, err := file.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	// Read to EOF within the XML cap to verify the ZIP size and checksum even
	// when only part of a worksheet fits in the text sent to the model.
	data, err := io.ReadAll(io.LimitReader(r, maxXLSXXMLBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxXLSXXMLBytes {
		return fmt.Errorf("单个表格 XML 超过 8 MB")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for stop == nil || !stop() {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := visit(decoder, token); err != nil {
			return err
		}
	}
	return nil
}

func docxAttachmentText(data []byte) (string, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	f, err := archive.Open("word/document.xml")
	if err != nil {
		return "", err
	}
	defer f.Close()
	decoder := xml.NewDecoder(io.LimitReader(f, 8<<20))
	var text strings.Builder
	const word = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	for text.Len() < maxDocumentText {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		switch tag := token.(type) {
		case xml.StartElement:
			switch {
			case tag.Name == (xml.Name{Space: word, Local: "t"}):
				var part string
				if err := decoder.DecodeElement(&part, &tag); err != nil {
					return "", err
				}
				text.WriteString(strings.ToValidUTF8(part[:min(len(part), maxDocumentText-text.Len())], ""))
			case tag.Name.Space == word && (tag.Name.Local == "br" || tag.Name.Local == "tab"):
				text.WriteByte(' ')
			}
		case xml.EndElement:
			if tag.Name == (xml.Name{Space: word, Local: "p"}) {
				text.WriteByte('\n')
			}
		}
	}
	return strings.TrimSpace(text.String()), nil
}
