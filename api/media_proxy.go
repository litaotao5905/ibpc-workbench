package api

import (
	"bytes"
	"encoding/xml"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/service"
)

func (h *Handler) handleMediaProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	targetURL := strings.TrimSpace(r.URL.Query().Get("url"))
	actor := service.ActorFromUser(userFrom(r))
	res, err := h.svc.GetExternalMediaResource(actor.OpenID, targetURL)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrResourceBadRequest):
			h.error(w, http.StatusBadRequest, "无效的飞书媒体链接")
		case errors.Is(err, service.ErrResourceNotFound):
			h.error(w, http.StatusNotFound, err.Error())
		case errors.Is(err, feishu.ErrResourceTooLarge):
			h.error(w, http.StatusRequestEntityTooLarge, "资源超过 30 MB 上限")
		default:
			h.serviceError(w, http.StatusBadGateway, "下载媒体资源失败: ", err)
		}
		return
	}
	serveFileResource(w, r, res, sanitizeDownloadName(r.URL.Query().Get("name"), "文件"))
}

func serveFileResource(w http.ResponseWriter, r *http.Request, res *service.MessageResource, name string) {
	hdr := w.Header()
	ct := res.ContentType
	preview := r.URL.Query().Get("preview") == "1"
	policy := "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'; sandbox"
	disposition := contentDisposition(ct, name)
	if preview && ct == "application/pdf" {
		policy = "frame-ancestors 'self'"
		disposition = "inline" + strings.TrimPrefix(disposition, "attachment")
	} else if preview && ct == "application/octet-stream" && strings.EqualFold(filepath.Ext(name), ".svg") && isSVG(res.Data) {
		ct = "image/svg+xml"
		disposition = contentDisposition(ct, name)
	}
	hdr.Set("Content-Type", ct)
	hdr.Set("Content-Disposition", disposition)
	if !strings.HasPrefix(r.URL.Path, "/api/conversations/") && !strings.HasPrefix(r.URL.Path, "/api/comm-chats/") && strings.HasPrefix(ct, "image/") && strings.HasPrefix(disposition, "inline") {
		hdr.Set("Cache-Control", "private, max-age=3600")
	} else {
		hdr.Set("Cache-Control", "private, no-store")
	}
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("X-Frame-Options", "SAMEORIGIN")
	hdr.Set("Content-Security-Policy", policy)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(res.Data))
}

func isSVG(data []byte) bool {
	if len(data) > 4096 {
		data = data[:4096]
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		if root, ok := token.(xml.StartElement); ok {
			return root.Name.Local == "svg" && root.Name.Space == "http://www.w3.org/2000/svg"
		}
	}
}
