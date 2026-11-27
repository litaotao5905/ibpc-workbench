package feishu

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveWorkspaceNode(t *testing.T) {
	const folder = "fldExternal01"
	const doc = "docExternal01"
	const wiki = "wikiExternal01"
	const userURL = "https://outside.feishu.cn/"
	tests := []struct {
		name, path, metaType, meta, browse, fallback, wantError string
		want                                                    WSNode
	}{
		{name: "external folder", path: "drive/folder/" + folder, metaType: "folder",
			meta:   `{"code":0,"data":{"metas":[{"doc_token":"fldExternal01","doc_type":"folder","title":"外部目录","url":"https://owner.feishu.cn/drive/folder/fldExternal01?from=share"}]}}`,
			browse: `{"code":0,"data":{"files":[]}}`, fallback: "备用名称",
			want: WSNode{Source: "drive", Kind: "folder", Token: folder, ObjType: "folder", Name: "外部目录", URL: "https://owner.feishu.cn/drive/folder/" + folder, Expandable: true}},
		{name: "readable folder without metadata", path: "drive/folder/" + folder, metaType: "folder",
			meta:   `{"code":1061002,"msg":"unsupported folder type"}`,
			browse: `{"code":0,"data":{"files":[]}}`, fallback: "备用名称",
			want: WSNode{Source: "drive", Kind: "folder", Token: folder, ObjType: "folder", Name: "备用名称", URL: userURL + "drive/folder/" + folder, Expandable: true}},
		{name: "folder denied despite metadata", path: "drive/folder/" + folder, metaType: "folder",
			meta:   `{"code":0,"data":{"metas":[{"doc_token":"fldExternal01","doc_type":"folder","title":"外部目录"}]}}`,
			browse: `{"code":1234567,"msg":"cross tenant denied"}`, wantError: "外部共享文件夹：读取云盘目录失败 [code=1234567]: cross tenant denied"},
		{name: "wiki", path: "wiki/" + wiki,
			want: WSNode{Source: "wiki", Kind: "node", Token: wiki, SpaceID: "external-space", ObjType: "docx", Name: "外部知识库", URL: userURL + "wiki/" + wiki, Expandable: true}},
		{name: "docx", path: "docx/" + doc, metaType: "docx",
			meta: `{"code":0,"data":{"metas":[{"doc_token":"docExternal01","doc_type":"docx","title":"外部文档","url":"https://untrusted.example/docx/docExternal01"}]}}`,
			want: WSNode{Source: "drive", Kind: "file", Token: doc, ObjType: "docx", Name: "外部文档", URL: userURL + "docx/" + doc}},
		{name: "docx denied", path: "docx/" + doc, metaType: "docx",
			meta: `{"code":0,"data":{"metas":[],"failed_list":[{"token":"docExternal01","code":1061004}]}}`, fallback: "备用名称",
			wantError: "找不到该飞书文件，或当前用户无权读取"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node, err := WorkspaceLinkNode(userURL + tt.path + "?from=share#heading")
			if err != nil {
				t.Fatal(err)
			}
			calls := make(chan string, 4)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+testUserAccessToken {
					t.Errorf("authorization = %q", r.Header.Get("Authorization"))
				}
				calls <- r.URL.Path
				switch r.URL.Path {
				case "/open-apis/drive/v1/metas/batch_query":
					body := readBody(t, r)
					docs, _ := body["request_docs"].([]any)
					if r.Method != http.MethodPost || body["with_url"] != true || len(docs) != 1 {
						t.Errorf("unexpected metadata request: %s %v", r.Method, body)
					} else if d, _ := docs[0].(map[string]any); d["doc_type"] != tt.metaType || d["doc_token"] != node.Token {
						t.Errorf("unexpected requested doc: %v", d)
					}
					fmt.Fprint(w, tt.meta)
				case "/open-apis/drive/v1/files":
					if r.URL.Query().Get("folder_token") != folder {
						t.Errorf("unexpected directory request: %s", r.URL)
					}
					fmt.Fprint(w, tt.browse)
				case "/open-apis/wiki/v2/spaces/get_node":
					if r.URL.Query().Get("token") != wiki {
						t.Errorf("unexpected wiki request: %s", r.URL)
					}
					fmt.Fprint(w, `{"code":0,"data":{"node":{"space_id":"external-space","node_token":"wikiExternal01","obj_type":"docx","title":"外部知识库","has_child":true}}}`)
				default:
					t.Errorf("unexpected upstream path: %s", r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			cfg := newTestConfig(srv.URL)
			im := NewIMService(newUserAuthedClient(cfg), cfg)
			got, err := im.ResolveWorkspaceNode(node, tt.fallback)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) || got != (WSNode{}) {
					t.Fatalf("got %+v, %v; want error containing %q", got, err, tt.wantError)
				}
			} else if err != nil || got != tt.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tt.want)
			}
			wantCalls := 1
			if tt.browse != "" {
				wantCalls++
			}
			if len(calls) != wantCalls {
				t.Fatalf("upstream calls = %d, want %d", len(calls), wantCalls)
			}
		})
	}
}

func TestWorkspaceLinkNodeRejectsInvalidURL(t *testing.T) {
	for _, raw := range []string{
		"javascript:alert(1)",
		"https://a.feishu.cn.example/docx/docExternal01",
		"https://login@a.feishu.cn/docx/docExternal01",
		"https://a.feishu.cn:8080/docx/docExternal01",
		"https://a.feishu.cn/drive/folder/",
	} {
		if _, err := WorkspaceLinkNode(raw); err != ErrInvalidWorkspaceURL {
			t.Errorf("%q: got %v, want ErrInvalidWorkspaceURL", raw, err)
		}
	}
}
