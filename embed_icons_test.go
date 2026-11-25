package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmbeddedWorkbenchIcons(t *testing.T) {
	want := map[string][2]int{
		"web/favicon-workbench.png": {32, 32},
		"web/icons/icon-32.png":     {32, 32},
		"web/icons/icon-64.png":     {64, 64},
		"web/icons/icon-128.png":    {128, 128},
		"web/icons/icon-180.png":    {180, 180},
		"web/apple-touch-icon.png":  {180, 180},
		"web/icons/icon-192.png":    {192, 192},
		"web/brand-workbench.png":   {512, 512},
		"web/icons/icon-512.png":    {512, 512},
		"web/icons/icon-1024.png":   {1024, 1024},
	}
	for name, size := range want {
		b, err := webFS.ReadFile(name)
		if err != nil {
			t.Errorf("缺少嵌入图标 %s: %v", name, err)
			continue
		}
		w, h, ok := pngSize(b)
		if !ok || w != size[0] || h != size[1] {
			t.Errorf("%s 尺寸应为 %dx%d，实际 ok=%v %dx%d", name, size[0], size[1], ok, w, h)
		}
	}
	for _, name := range []string{"web/brand-dolphin.png", "web/favicon-dolphin.png", "web/brand-yumchina.png", "web/favicon-yumchina.png"} {
		if _, err := webFS.ReadFile(name); err == nil {
			t.Errorf("旧品牌图标仍被嵌入: %s", name)
		}
	}

	raw, err := webFS.ReadFile("web/manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Name  string `json:"name"`
		Icons []struct {
			Src     string `json:"src"`
			Sizes   string `json:"sizes"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name == "" {
		t.Fatal("manifest 缺少 name")
	}
	seen := map[string]bool{}
	for _, icon := range manifest.Icons {
		seen[icon.Sizes] = true
		if icon.Purpose != "any" {
			t.Errorf("图标 %s purpose=%q，应保持方形画布 any，避免被裁成圆形", icon.Src, icon.Purpose)
		}
		if strings.Contains(icon.Src, "dolphin") {
			t.Errorf("manifest 仍引用海豚图标: %s", icon.Src)
		}
	}
	for _, size := range []string{"192x192", "512x512", "180x180", "32x32", "64x64"} {
		if !seen[size] {
			t.Errorf("manifest 缺少 %s", size)
		}
	}

	for _, page := range []string{"web/index.html", "web/login.html"} {
		html, err := webFS.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		text := string(html)
		for _, needle := range []string{
			"/favicon-workbench.png?v=20261123brand",
			"/apple-touch-icon.png?v=20261123brand",
			"/manifest.webmanifest?v=20261123brand",
			"/icons/icon-192.png?v=20261123brand",
			"/brand-workbench.png?v=20261123brand",
		} {
			if !strings.Contains(text, needle) {
				t.Errorf("%s 缺少 %s", page, needle)
			}
		}
		if strings.Contains(text, "dolphin") || strings.Contains(text, "yumchina") {
			t.Errorf("%s 仍引用旧图标", page)
		}
	}
}

func pngSize(b []byte) (int, int, bool) {
	if len(b) < 24 || string(b[:8]) != "\x89PNG\r\n\x1a\n" {
		return 0, 0, false
	}
	w := int(b[16])<<24 | int(b[17])<<16 | int(b[18])<<8 | int(b[19])
	h := int(b[20])<<24 | int(b[21])<<16 | int(b[22])<<8 | int(b[23])
	return w, h, w > 0 && h > 0
}
