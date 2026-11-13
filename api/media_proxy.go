package api

import (
	"net/http"
	"strconv"
	"strings"
)

// handleMediaProxy 代理下载飞书图片附件（带用户/租户 Token 认证，并带本地缓存）
func (h *Handler) handleMediaProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	targetURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if targetURL == "" || !strings.HasPrefix(targetURL, "https://open.feishu.cn/") {
		h.error(w, http.StatusBadRequest, "无效的飞书媒体链接")
		return
	}

	res, err := h.svc.GetExternalMediaResource(targetURL)
	if err != nil {
		h.serviceError(w, http.StatusBadGateway, "下载媒体资源失败", err)
		return
	}

	hdr := w.Header()
	hdr.Set("Content-Type", res.ContentType)
	hdr.Set("Content-Length", strconv.Itoa(len(res.Data)))
	hdr.Set("Cache-Control", "public, max-age=86400")
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; sandbox")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(res.Data)
	}
}
