package feishu

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ibpc-workbench/model"
)

func TestUpdateDevEnvDocChecksPrivacyBeforeWriting(t *testing.T) {
	const token = "docxTest64"
	const owner = "ou_owner"
	for _, scenario := range []struct {
		name                     string
		owner, share, members    string
		missingScope, failInsert bool
		wantWrites               int
		wantErr                  error
	}{
		{name: "private", owner: owner, share: "closed", members: "[]", wantWrites: 2},
		{name: "not owner", owner: "ou_other", share: "closed", members: "[]", wantErr: ErrDevDocNotPrivate},
		{name: "open link", owner: owner, share: "tenant_readable", members: "[]", wantErr: ErrDevDocNotPrivate},
		{name: "collaborator", owner: owner, share: "closed", members: `[{"member_type":"openchat","member_id":"oc_test"}]`, wantErr: ErrDevDocNotPrivate},
		{name: "missing permission", owner: owner, share: "closed", missingScope: true, wantErr: ErrDevDocPermission},
		{name: "insert fails, old text untouched", owner: owner, share: "closed", members: "[]", failInsert: true, wantWrites: 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var writes int
			docPath := "/open-apis/docx/v1/documents/" + token
			rootPath := docPath + "/blocks/" + token
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+testUserAccessToken {
					t.Error("document operation must use the owner's personal authorization")
				}
				switch r.Method + " " + r.URL.Path {
				case "POST /open-apis/drive/v1/metas/batch_query":
					if r.URL.Query().Get("user_id_type") != "open_id" {
						t.Error("metadata should return owner open_id")
					}
					fmt.Fprintf(w, `{"code":0,"data":{"metas":[{"doc_token":%q,"doc_type":"docx","owner_id":%q}]}}`, token, scenario.owner)
				case "GET /open-apis/drive/v2/permissions/" + token + "/public":
					fmt.Fprintf(w, `{"code":0,"data":{"permission_public":{"link_share_entity":%q}}}`, scenario.share)
				case "GET /open-apis/drive/v1/permissions/" + token + "/members":
					if scenario.missingScope {
						w.WriteHeader(http.StatusForbidden)
						fmt.Fprint(w, `{"code":99991672,"msg":"forbidden"}`)
						return
					}
					fmt.Fprintf(w, `{"code":0,"data":{"items":%s}}`, scenario.members)
				case "GET " + docPath:
					fmt.Fprint(w, `{"code":0,"data":{"document":{"revision_id":7}}}`)
				case "GET " + rootPath:
					if r.URL.Query().Get("document_revision_id") != "7" {
						t.Error("read must use the selected revision")
					}
					fmt.Fprintf(w, `{"code":0,"data":{"block":{"block_id":%q,"block_type":1,"children":["old-a","old-b"]}}}`, token)
				case "POST " + rootPath + "/children":
					writes++
					var body struct {
						Index    int
						Children []json.RawMessage
					}
					if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Children) != 2 || body.Index != 0 {
						t.Error("expected replacement in two text blocks at the start")
					}
					if !strings.Contains(string(body.Children[0]), "example-password") || !strings.Contains(string(body.Children[0]), "example-private-key") {
						t.Error("replacement should include both configured credential methods")
					}
					if scenario.failInsert {
						fmt.Fprint(w, `{"code":1770001,"msg":"secret value example-password"}`)
						return
					}
					fmt.Fprint(w, `{"code":0,"data":{"document_revision_id":8}}`)
				case "DELETE " + rootPath + "/children/batch_delete":
					writes++
					var body map[string]int
					if json.NewDecoder(r.Body).Decode(&body) != nil || body["start_index"] != 2 || body["end_index"] != 4 || r.URL.Query().Get("document_revision_id") != "8" {
						t.Error("delete must target only the old body at the new revision")
					}
					fmt.Fprint(w, `{"code":0,"data":{"document_revision_id":9}}`)
				default:
					t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer upstream.Close()
			cfg := newTestConfig(upstream.URL)
			client := newUserAuthedClient(cfg)
			auth := client.GetUserAuth()
			auth.OpenID = owner
			client.SetUserAuth(auth)
			drive := NewDriveSecureService(client, cfg)
			dev := testDevProfile()
			dev.Server.Credentials = []model.ServerCredential{
				{Type: model.ServerAuthPassword, Username: "password-user", Password: "example-password"},
				{Type: model.ServerAuthSSHKey, Username: "key-user", SSHKey: "example-private-key\n" + strings.Repeat("x", 49000)},
			}
			doc, err := drive.UpdateDevEnvDoc(token, "https://feishu.cn/docx/"+token, owner, dev)
			if writes != scenario.wantWrites {
				t.Fatalf("secret writes/deletes: got %d, want %d", writes, scenario.wantWrites)
			}
			switch {
			case scenario.wantErr != nil:
				if !errors.Is(err, scenario.wantErr) {
					t.Fatalf("got %v, want %v", err, scenario.wantErr)
				}
			case scenario.failInsert:
				if err == nil || strings.Contains(err.Error(), "example-password") {
					t.Fatal("insert error should hide upstream secret values")
				}
			default:
				if err != nil || doc.DocToken != token || doc.ContentHash != DevProfileHash(dev) {
					t.Fatalf("update failed: %v", err)
				}
			}
		})
	}
}
