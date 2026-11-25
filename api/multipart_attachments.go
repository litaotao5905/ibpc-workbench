package api

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"

	"ibpc-workbench/service"
)

func readMultipartAttachments(w http.ResponseWriter, r *http.Request) ([]service.ListAttachment, error) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "multipart/form-data" {
		return nil, nil
	}
	const bodyLimit = service.MaxListAttachmentBytes + maxRequestBody
	r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
	// Allow any file that fits in the bounded body to remain in memory.
	if err := r.ParseMultipartForm(bodyLimit); err != nil {
		return nil, fmt.Errorf("附件格式无效或超过 20 MB：%w", err)
	}
	defer func() { r.MultipartForm.File = nil }()
	defer r.MultipartForm.RemoveAll()

	headers := r.MultipartForm.File["attachments"]
	if len(headers) > service.MaxListAttachments {
		return nil, fmt.Errorf("最多添加 %d 个附件", service.MaxListAttachments)
	}
	var total int64
	files := make([]service.ListAttachment, 0, len(headers))
	for _, header := range headers {
		total += header.Size
		if header.Size == 0 || total > service.MaxListAttachmentBytes {
			return nil, errors.New("附件不能为空，合计不能超过 20 MB")
		}
		f, err := header.Open()
		if err != nil {
			return nil, err
		}
		data := make([]byte, header.Size)
		_, err = io.ReadFull(f, data)
		_ = f.Close()
		if err != nil {
			return nil, errors.New("读取附件失败")
		}
		files = append(files, service.ListAttachment{Name: filepath.Base(header.Filename), Data: data})
	}
	return files, nil
}
