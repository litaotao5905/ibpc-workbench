# 智能提单 V2 服务

使用 `POST /api/lists/{id}/ticket-agent` 发起草稿或续轮，使用 `GET /api/lists/{id}/ticket-agent?draft_id=…` 恢复。沿用当前登录会话与 `X-Workbench-Project`。调用条件为项目访问权限、清单开放编辑和本人实时飞书源权限。

```json
{"draft_revision":0,"list_id":"demo-list","message":"HR 门户登录提示系统异常","current_fields":{}}
```

```json
{
  "code": 0,
  "data": {
    "draft_id": "8eebaf47-43c2-41d4-85fe-3a68743d1f40",
    "draft_revision": 2,
    "reply": "请补充发生问题的环境。",
    "field_changes": {"标题":"HR 门户登录异常"},
    "fields": {"标题":{"value":"HR 门户登录异常","source":"ai","confirmed":false,"modified_revision":2}},
    "questions": [{"field":"环境","message":"生产还是测试环境？"}],
    "warnings": [{"code":"similar_search_unavailable","message":"暂时无法验证相似问题的访问权限。"}],
    "evidence": [],
    "ready_to_submit": false
  }
}
```

- 首轮可发空 JSON 对象先取草稿 ID。续轮发送 `draft_id`、`draft_revision` 和消息。仅首轮接受客户端对话种子 `history`，只接收 `user` 和 `assistant` 文本。后续使用服务端最多 20 条对话。
- `current_fields` 发送人工修改增量。空字符串显式锁定清空值。没有消息或附件时只保存手工值。手工值的 `source` 为 `user`，`confirmed` 为 `true`，其 `modified_revision` 标记修改时的版本。用户可以编辑 AI 值来确认它。
- `field_changes` 是本轮的 AI 补丁。`fields` 是保存后的全量字段状态。客户端需忽略比当前版本旧的响应，并保护正在编辑的本地字段。
- AI 开始前先保存手工修改并预留版本。较新编辑会使晚到的 AI 回复返回 HTTP 409 和最新可见快照，补丁和证据为空。手工编辑可以使用最近一次收到的版本抢占正在运行的 AI，同字段已有更新的手工编辑时返回 409。客户端基于新版本重试尚未保存的改动。
- 无法运行模型和模型超时分别返回 `agent_unavailable` 和 `agent_timeout`，HTTP 200 包含已保存的草稿 ID 和版本，可使用该版本重试。无会话或缺个人授权返回 401，项目或清单访问被拒返回 403/404，飞书权限查询暂时不可用返回 503。
- 上传使用 multipart，`payload` 放上述 JSON，文件使用重复的 `attachments` 项。沿用最多 5 个文件、合计 20 MB 的校验。草稿仅保存文本状态，浏览器保管原始文件用于最终提交。
- `ready_to_submit` 提示可见表单符合当前字段校验且没有待答问题。用户确认时仍使用原 `POST /api/lists/{id}/records` 与同一提交动作的 `client_token`。旧 `ai-assist` 可继续调用。
- 草稿按项目、OpenID 和清单隔离持久化。每组最多 16 份，访问窗口为最后保存后 7 天，下一次保存时清理过期条目。权限或当前人员范围变更后重新校验，清单重新绑定源时清空旧草稿字段。
- 日期、数字、选项和人员沿用写回字段规则。Pi 的人员及样例只来自当前用户当前清单快照。配置的标题字段或可编辑主字段及配置的摘要字段作为固定追问；其余问题由 Pi 提出。

## A 的 AuthorizedSearch 对接

聚合版本初始化知识服务后，在根 WorkbenchService 注入如下适配器。范围固定为当前清单、`issue-assist` 和 `SourceList`。成功返回的候选还需匹配本人实时可见的记录。来源仅用于展示，证据不会落入草稿或送入 Pi 的上下文。A 网关缺失或返回错误时证据为空。`partial` 显示为覆盖提醒，所有相似候选带 `uncertain: true`，由用户判断是否重复。

```go
// In the integration branch, with the knowledge and service packages imported.
func bindTicketSearch(workbench *service.WorkbenchService, authorized knowledge.Searcher) {
    workbench.SetTicketAuthorizedSearch(func(ctx context.Context, req service.TicketSearchRequest) (service.TicketSearchResult, error) {
        result, err := authorized.AuthorizedSearch(ctx, req.ProjectID, req.OpenID, knowledge.Scope{
            Feature: req.Feature, SourceIDs: []string{req.ListID},
            SourceTypes: []knowledge.SourceType{knowledge.SourceList},
        }, knowledge.Query{Text: req.Text, Limit: req.Limit})
        if err != nil {
            return service.TicketSearchResult{}, err
        }
        if result.Coverage != knowledge.CoverageComplete && result.Coverage != knowledge.CoveragePartial {
            return service.TicketSearchResult{}, knowledge.ErrUnavailable
        }
        out := service.TicketSearchResult{Partial: result.Coverage == knowledge.CoveragePartial}
        for _, hit := range result.Hits {
            if hit.Invalid || hit.Type != knowledge.SourceList {
                continue
            }
            out.Hits = append(out.Hits, service.TicketSearchHit{
                ProjectID: hit.ProjectID, OpenID: hit.OpenID, SourceID: hit.SourceID,
                RecordID: hit.RecordID, URL: hit.URL,
            })
        }
        return out, nil
    })
}
```

## 验证及回滚

运行 `go test -race ./api ./service -run '^TestTicketAgent'` 验证草稿、权限和模型 mock。运行 `go test ./...` 验证旧接口和写回回归。真实 Pi、飞书和知识源需要在集成分支以试验账号核验。回滚时在集成分支撤回服务提交，客户端切换回 `ai-assist`；已有记录提交走原端点。
