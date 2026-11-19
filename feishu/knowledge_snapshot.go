package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"ibpc-workbench/model"
)

const knowledgeRecordPageSize = 200

// FetchKnowledgeList reads the same Bitable fields and records as ListDataForViewer,
// using only live personal-token requests. Revision is metadata, never an ACL proof.
func (b *BitableService) FetchKnowledgeList(ctx context.Context, appToken, tableID, viewID string, firstPageOnly bool) (*model.ListCache, error) {
	app := "/open-apis/bitable/v1/apps/" + url.PathEscape(appToken) + "/tables"
	table := app + "/" + url.PathEscape(tableID)
	var rev int64
	// Table metadata may have a different permission from the fields and records.
	// The latter must both be verified regardless of the revision's availability.
	_, revisionErr := knowledgePages[model.BitableTableInfo](ctx, b.client, app, url.Values{"page_size": {"100"}}, 0, false, func(items []model.BitableTableInfo) {
		for _, item := range items {
			if item.TableID == tableID {
				rev = item.Revision
			}
		}
	})
	if revisionErr != nil {
		rev = 0
	}
	var defs []bitableFieldItem
	if _, err := knowledgePages[bitableFieldItem](ctx, b.client, table+"/fields", url.Values{"page_size": {"100"}}, 0, false, func(items []bitableFieldItem) {
		defs = append(defs, items...)
	}); err != nil {
		return nil, err
	}
	fields := genericListFields(defs)
	types := genericFieldTypes(fields)
	query := url.Values{"page_size": {strconv.Itoa(knowledgeRecordPageSize)}, "automatic_fields": {"true"}}
	if viewID != "" {
		query.Set("view_id", viewID)
	}
	records := []model.ListRecord{}
	partial, err := knowledgePages[bitableRecordItem](ctx, b.client, table+"/records", query, knowledgeRecordPageSize, firstPageOnly, func(items []bitableRecordItem) {
		for _, item := range items {
			records = append(records, genericListRecord(item, types))
		}
	})
	if err != nil {
		return nil, err
	}
	return &model.ListCache{Revision: rev, Fields: fields, Records: records, Partial: partial, LastSyncedAt: time.Now().UTC()}, nil
}

func knowledgePages[T any](ctx context.Context, client *Client, path string, query url.Values, recordPageSize int, firstPageOnly bool, consume func([]T)) (bool, error) {
	tokens := make(map[string]bool)
	for page := 0; page < maxBitablePages; page++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		raw, err := client.DoUserRequest("GET", path+"?"+query.Encode(), nil)
		if err != nil {
			return false, err
		}
		var response struct {
			Code *int `json:"code"`
			Data *struct {
				HasMore   *bool           `json:"has_more"`
				PageToken string          `json:"page_token"`
				Items     json.RawMessage `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &response); err != nil {
			return false, err
		}
		if response.Code == nil || *response.Code != 0 || response.Data == nil {
			return false, errors.New("Feishu did not verify the requested page")
		}
		data := response.Data
		// Record coverage must be explicit even for a one-page response.
		if recordPageSize > 0 && data.HasMore == nil {
			return false, errors.New("Feishu did not report knowledge record coverage")
		}
		hasMore := data.HasMore != nil && *data.HasMore
		if hasMore && (data.PageToken == "" || tokens[data.PageToken]) {
			return false, errors.New("Feishu returned invalid knowledge pagination")
		}
		var items []T
		if len(data.Items) == 0 || json.Unmarshal(data.Items, &items) != nil {
			return false, errors.New("Feishu returned an invalid knowledge item list")
		}
		if recordPageSize > 0 && len(items) > recordPageSize {
			return false, errors.New("Feishu exceeded the requested knowledge record page size")
		}
		consume(items)
		if !hasMore || firstPageOnly {
			return hasMore, ctx.Err()
		}
		tokens[data.PageToken] = true
		query.Set("page_token", data.PageToken)
	}
	return false, fmt.Errorf("Feishu knowledge pagination exceeded %d pages", maxBitablePages)
}

// FetchKnowledgeCitations returns only Feishu-generated record URLs for the
// specified user and table. Missing or unverifiable links fail the entire set.
func (b *BitableService) FetchKnowledgeCitations(ctx context.Context, appToken, tableID string, recordIDs []string) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(recordIDs) == 0 || len(recordIDs) > 100 {
		return nil, errors.New("invalid record count for Feishu citations")
	}
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records/batch_get",
		url.PathEscape(appToken), url.PathEscape(tableID))
	raw, err := b.client.DoUserRequest("POST", path, map[string]any{"record_ids": recordIDs, "with_shared_url": true})
	if err != nil {
		return nil, err
	}
	var response struct {
		Code *int `json:"code"`
		Data struct {
			Records []struct {
				RecordID string `json:"record_id"`
				URL      string `json:"shared_url"`
			} `json:"records"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	if response.Code == nil || *response.Code != 0 {
		return nil, errors.New("Feishu did not verify the requested citations")
	}
	links := make(map[string]string, len(recordIDs))
	for _, record := range response.Data.Records {
		if _, duplicate := links[record.RecordID]; duplicate || !IsFeishuRecordURL(record.URL) {
			return nil, errors.New("Feishu returned an invalid knowledge citation")
		}
		links[record.RecordID] = record.URL
	}
	if len(links) != len(recordIDs) {
		return nil, errors.New("Feishu returned an unexpected number of knowledge citations")
	}
	for _, id := range recordIDs {
		if links[id] == "" {
			return nil, errors.New("Feishu did not return a requested knowledge citation")
		}
	}
	return links, ctx.Err()
}
