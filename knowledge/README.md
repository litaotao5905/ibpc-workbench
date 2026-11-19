# AuthorizedSearch 对接

B/D 注入 `knowledge.Searcher`，从服务端鉴权上下文传入当前项目 ID 和 OpenID，由调用方为功能设置固定的 `Scope.Feature`。`SourceIDs` 和 `SourceTypes` 为可选范围，`Query.Fields` 按源字段名精确匹配。可运行的调用示例见 `example_test.go`，单元测试可注入 `knowledgetest.SearchFunc`。

调用方只在返回成功时消费本次 `Result.Hits`。每个命中携带来源、记录 ID、引用 URL 和源版本。AI 请求使用本次授权返回的证据。重试、切换项目或再次发给模型前重新调用接口。权限中断时清除上次调用的证据和引用。覆盖状态为 `partial` 时，提示结果只涵盖当前已核验数据的一部分。

服务端每次调用校验项目、用户源权限和功能权限，并在交付结果前再次检查。权限无法验证时返回 `ErrAccessDenied`，错误结果没有可消费的证据。集成完成前，mock 仅用于测试。

## 工作台集成

从已选定项目的 `*service.WorkbenchService` 创建并复用 `NewKnowledgeSearcher(policy)`。默认项目的项目 ID 为 `default`。`policy` 使用传入的当前项目和用户来验证自己的功能授权，对未知功能返回 `false`。清单 ID 可以用 `Scope.SourceIDs` 限定，指定列表内任一授权无法验证时，整个调用失败并返回空结果。

默认读取全部本人可见记录，飞书每页 200 条。`Scope.FirstPageOnly` 可显式限制每张表最多一页，每页最多 200 条。飞书确认还有下一页时返回 `partial`，确认没有下一页时返回 `complete`，即使恰好有 200 条。权限不足、请求故障、覆盖状态缺失或分页异常返回 `ErrAccessDenied`。接入方将整个结果的 `Coverage` 传到界面，因此即使分页内没有命中，用户仍能看到只查询了部分记录的提示。检索使用进程内索引，按项目、OpenID 和来源隔离。数据快照比较使用 revision、记录修改时间和内容摘要。摘要覆盖完整记录 ID 集合和可见字段，用于识别同总数增删以及没有变更时间的权限或内容变化。

清单适配复用 `ListDataForViewer` 使用的飞书字段转换和 `ListCache` 格式。知识请求在检索前和返回前分别用本人 OAuth 令牌读字段及记录，并批量取得实际记录引用。第二轮核验发现项目、功能、来源、记录或列有变化时，丢弃整批结果。调用方应在最终模型请求处即时调用，缓存或持久化的摘要需要再次验证其证据。

## 验证和回滚

- `go test -race -run 'Knowledge|ExampleSearcher' ./...` 覆盖同一项目不同用户行列隔离、权限交集和撤销、部分分页、来源引用、同总数增删、字段变化和索引幂等。
- 集成依赖工作台当前项目实例、功能授权策略和可用的飞书个人 OAuth。完整搜索读取源快照两次，响应时间与清单数量和记录规模相关。集成验收同时记录两种覆盖模式的耗时、分页请求数和 HTTP 429；超过客户端重试预算的限流会拒绝整次检索。
- 回滚时停用 `NewKnowledgeSearcher` 的调用点，随后回退本分支提交。索引仅存进程内存，无索引文件或数据库迁移。

集成时以 PR #17 的 `knowledge` 契约为准，保留 `Scope.FirstPageOnly`。B/D 接入应向上游传递 `Result.Coverage`，界面据此展示覆盖提示。真实飞书租户需使用权限不同的两个账号验证同一清单的行列可见性，并随测试操作复核撤权和跨项目切换。
