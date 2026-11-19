package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ibpc-workbench/model"
)

const knowledgeRecordPageSize = 200

// FetchKnowledgeList reads the same Bitable fields and records as ListDataForViewer,
// using only live personal-token requests. Revision is metadata, never an ACL proof.
func (b *BitableService) FetchKnowledgeList(ctx context.Context, appToken, tableID, viewID string, firstPageOnly bool) (*model.ListCache, error) {
	rev, fields, err := b.fetchKnowledgeMeta(ctx, appToken, tableID)
	if err != nil {
		return nil, err
	}
	table := "/open-apis/bitable/v1/apps/" + url.PathEscape(appToken) + "/tables/" + url.PathEscape(tableID)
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

// FetchKnowledgeListRecords reads only the requested Bitable records and their
// Feishu-generated shared URLs using the caller's live personal token. Any record
// listed as forbidden, absent, duplicated, or lacking a valid shared_url is omitted.
func (b *BitableService) FetchKnowledgeListRecords(ctx context.Context, appToken, tableID string, recordIDs []string) (*model.ListCache, map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	seenIDs := make(map[string]bool, len(recordIDs))
	uniqueIDs := make([]string, 0, len(recordIDs))
	for _, id := range recordIDs {
		id = strings.TrimSpace(id)
		if id == "" || seenIDs[id] {
			continue
		}
		seenIDs[id] = true
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 || len(uniqueIDs) > 100 {
		return nil, nil, errors.New("invalid record count for Feishu knowledge lookup")
	}
	rev, fields, err := b.fetchKnowledgeMeta(ctx, appToken, tableID)
	if err != nil {
		return nil, nil, err
	}
	path := fmt.Sprintf("/open-apis/bitable/v1/apps/%s/tables/%s/records/batch_get?user_id_type=open_id",
		url.PathEscape(appToken), url.PathEscape(tableID))
	raw, err := b.client.DoUserRequest("POST", path, map[string]any{
		"record_ids":       uniqueIDs,
		"with_shared_url":  true,
		"automatic_fields": true,
	})
	if err != nil {
		return nil, nil, err
	}
	var response struct {
		Code *int `json:"code"`
		Data struct {
			Records []struct {
				RecordID         string                 `json:"record_id"`
				LastModifiedTime int64                  `json:"last_modified_time"`
				Fields           map[string]interface{} `json:"fields"`
				URL              string                 `json:"shared_url"`
			} `json:"records"`
			ForbiddenRecordIDs []string `json:"forbidden_record_ids"`
			AbsentRecordIDs    []string `json:"absent_record_ids"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, nil, err
	}
	if response.Code == nil || *response.Code != 0 {
		return nil, nil, errors.New("Feishu did not verify the requested knowledge records")
	}
	requested := make(map[string]bool, len(recordIDs))
	for _, id := range recordIDs {
		requested[id] = true
	}
	denied := make(map[string]bool, len(response.Data.ForbiddenRecordIDs)+len(response.Data.AbsentRecordIDs))
	for _, id := range response.Data.ForbiddenRecordIDs {
		denied[id] = true
	}
	for _, id := range response.Data.AbsentRecordIDs {
		denied[id] = true
	}
	types := genericFieldTypes(fields)
	records := make([]model.ListRecord, 0, len(response.Data.Records))
	citations := make(map[string]string, len(response.Data.Records))
	seen := make(map[string]bool, len(response.Data.Records))
	duplicates := make(map[string]bool)
	for _, item := range response.Data.Records {
		if !requested[item.RecordID] || denied[item.RecordID] || !IsFeishuRecordURL(item.URL) {
			continue
		}
		if seen[item.RecordID] {
			duplicates[item.RecordID] = true
			continue
		}
		seen[item.RecordID] = true
		citations[item.RecordID] = item.URL
		records = append(records, genericListRecord(bitableRecordItem{
			RecordID:         item.RecordID,
			LastModifiedTime: item.LastModifiedTime,
			Fields:           item.Fields,
		}, types))
	}
	if len(duplicates) > 0 {
		filtered := records[:0]
		for _, rec := range records {
			if duplicates[rec.RecordID] {
				delete(citations, rec.RecordID)
				continue
			}
			filtered = append(filtered, rec)
		}
		records = filtered
	}
	return &model.ListCache{Revision: rev, Fields: fields, Records: records, Partial: false, LastSyncedAt: time.Now().UTC()}, citations, ctx.Err()
}

func (b *BitableService) fetchKnowledgeMeta(ctx context.Context, appToken, tableID string) (int64, []model.ListField, error) {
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
	if errors.Is(revisionErr, ErrUserAuthRequired) || errors.Is(revisionErr, ErrUserAuthExpired) {
		return 0, nil, revisionErr
	}
	if revisionErr != nil {
		rev = 0
	}
	var defs []bitableFieldItem
	if _, err := knowledgePages[bitableFieldItem](ctx, b.client, table+"/fields", url.Values{"page_size": {"100"}}, 0, false, func(items []bitableFieldItem) {
		defs = append(defs, items...)
	}); err != nil {
		return 0, nil, err
	}
	return rev, genericListFields(defs), nil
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
