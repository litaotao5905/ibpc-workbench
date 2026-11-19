# 智能提单 V2 服务

使用 `POST /api/lists/{id}/ticket-agent` 发起草稿或续轮，使用 `GET /api/lists/{id}/ticket-agent?draft_id=…` 恢复。沿用当前登录会话与 `X-Workbench-Project`。调用条件为项目访问权限、清单开放编辑和本人实时飞书源权限。

```json
{"client_turn_id":"7d6dfc64-ed73-477f-890b-3a5960981271","draft_revision":0,"list_id":"demo-list","message":"HR 门户登录提示系统异常","current_fields":{}}
```

```json
{
  "code": 0,
  "data": {
    "draft_id": "8eebaf47-43c2-41d4-85fe-3a68743d1f40",
    "draft_revision": 2,
    "client_turn_id": "7d6dfc64-ed73-477f-890b-3a5960981271",
    "turn_status": "applied",
    "turn_revision": 2,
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

## 轮次重试和恢复

新客户端为每次操作生成一个 UUID `client_turn_id`，首次创建草稿也要发送。网络重试复用这一个 UUID 和原始请求，包括 `draft_id`、版本、人工修改和附件的名称、顺序与字节。同一 UUID 更换内容返回 HTTP 409，且不执行该请求。

如未收到首轮响应，可用 `GET /api/lists/{id}/ticket-agent?client_turn_id=…` 找回原草稿。已知草稿 ID 时可以同时传 `draft_id`。查询沿用当前项目、用户和清单并重新验证源权限。未找到返回 404，可用原 UUID 和原请求重发。旧客户端可继续使用 `draft_id` 恢复。

| `turn_status` | POST | 客户端处理 |
| --- | --- | --- |
| `pending` | 重发返回 202 | 服务端已保存轮次，继续通过 GET 查询。 |
| `applied` | 200 | 本轮已应用。本轮重试返回同一草稿和当前可见快照。 |
| `retryable` | 200 | Pi 超时、不可用或服务中断。恢复当前草稿后，用新 UUID 和最新版本主动重试。 |
| `conflict` | 409 | 使用最新草稿并保留本地手工编辑。需要重发时以新 UUID 和最新版本提交。 |

GET 成功返回 200 和同样的轮次状态。`draft_revision` 是返回快照的当前版本，`turn_revision` 是该轮落定时的版本。若两者不同，客户端只同步最新快照，保留更新的本地修改。重放不再次运行 Pi，也不重放知识证据。服务端接受轮次后在服务端时限内处理，单次断线不取消已接受轮次。回执随草稿持久化，每份草稿最多 128 个带 UUID 的轮次，随原草稿保留。完成的草稿可能因每组 16 份上限或过期而清理。省略 UUID 的旧调用保持原协议。

## A 的 AuthorizedSearch 对接

B 的普通构建提供 `SetTicketAuthorizedSearchFactory`。A 进入集成分支且 A/B 合并后，在集成入口 `main.go` 创建根工作台服务后调用 `bindTicketKnowledge(workbenchSvc)`，并加入以下接线函数。此接线属于集成分支，使用普通 `go build .`。每个项目使用独立的 A 检索器，授权使用当前用户与清单。配置缺失、离线模式或 A 返回错误时证据为空。

```go
package main

import (
	"context"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

func bindTicketKnowledge(root *service.WorkbenchService) {
	root.SetTicketAuthorizedSearchFactory(func(project *service.WorkbenchService) service.TicketAuthorizedSearch {
		search := project.NewKnowledgeSearcher(func(_ context.Context, p *model.Project, viewer *model.WorkbenchUser, feature string) bool {
			return feature == service.TicketKnowledgeFeature && service.CanAccessProject(p, viewer)
		})
		return func(ctx context.Context, req service.TicketSearchRequest) (service.TicketSearchResult, error) {
			list := project.GetListDef(req.ListID)
			if list == nil || !list.Editable || req.Feature != service.TicketKnowledgeFeature {
				return service.TicketSearchResult{}, knowledge.ErrAccessDenied
			}
			result, err := search.AuthorizedSearch(ctx, req.ProjectID, req.OpenID, knowledge.Scope{
				Feature: req.Feature, SourceIDs: []string{req.ListID}, SourceTypes: []knowledge.SourceType{knowledge.SourceList},
			}, knowledge.Query{Text: req.Text, Limit: req.Limit})
			if err != nil {
				return service.TicketSearchResult{}, err
			}
			if result.Coverage != knowledge.CoverageComplete && result.Coverage != knowledge.CoveragePartial {
				return service.TicketSearchResult{}, knowledge.ErrUnavailable
			}
			out := service.TicketSearchResult{Partial: result.Coverage == knowledge.CoveragePartial}
			for _, hit := range result.Hits {
				if !hit.Invalid && hit.Type == knowledge.SourceList {
					out.Hits = append(out.Hits, service.TicketSearchHit{
						ProjectID: hit.ProjectID, OpenID: hit.OpenID, SourceID: hit.SourceID,
						RecordID: hit.RecordID, URL: hit.URL,
					})
				}
			}
			return out, nil
		}
	})
}
```

证据仅供界面展示，不落入草稿或送入 Pi 的上下文。`partial` 显示为覆盖提醒，所有相似候选带 `uncertain: true`，由用户判断是否重复。

## 验证及回滚

运行 `go test -race ./api ./service -run '^TestTicketAgent'` 验证草稿、权限和模型。集成分支使用普通 `go build .` 及 `go test ./...`，以试验账号核验实际 Pi 和飞书源权限。回滚知识检索时移除集成入口的注册调用。回滚服务时撤回 B 的提交，客户端切回 `ai-assist`。
