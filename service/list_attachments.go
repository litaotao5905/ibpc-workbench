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
	"strings"
	"time"
	"unicode/utf8"

	"ibpc-workbench/model"
)

const (
	MaxListAttachments     = 5
	MaxListAttachmentBytes = 20 << 20
	maxDocumentText        = 24000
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
	message := ChatMessage{Role: "user", Content: text}
	if err := validateListAttachments(files); err != nil {
		return ChatMessage{}, err
	}
	if len(files) == 0 {
		return message, nil
	}
	message.Parts = []chatContentPart{{Type: "text", Text: text}}
	for _, file := range files {
		part, err := listAttachmentContext(file)
		if err != nil {
			return ChatMessage{}, err
		}
		message.Parts = append(message.Parts, part)
	}
	return message, nil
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
	case ".txt", ".text", ".md", ".markdown", ".csv", ".tsv", ".log", ".json", ".xml", ".yaml", ".yml":
		if utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
			text = string(data[:min(len(data), maxDocumentText)])
			text = strings.ToValidUTF8(text, "")
		}
	}
	if strings.TrimSpace(text) == "" {
		return chatContentPart{}, fmt.Errorf("%w：无法识别 %s 的内容，支持 PNG、JPEG、GIF、WebP、PDF、DOCX 和 UTF-8 文本", ErrListRecordInput, name)
	}
	return chatContentPart{Type: "text", Text: fmt.Sprintf("附件 %q 的内容：\n%s", name, text)}, nil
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
