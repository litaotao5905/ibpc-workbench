# AuthorizedSearch 对接

B/D 注入 `knowledge.Searcher`，从服务端鉴权上下文传入当前项目 ID 和 OpenID，由调用方为功能设置固定的 `Scope.Feature`。`SourceIDs` 和 `SourceTypes` 为可选范围，`Query.Fields` 按源字段名精确匹配。可运行的调用示例见 `example_test.go`，单元测试可注入 `knowledgetest.SearchFunc`。

调用方只在返回成功时消费本次 `Result.Hits`。每个命中携带来源、记录 ID、引用 URL 和源版本。AI 请求使用本次授权返回的证据。重试、切换项目或再次发给模型前重新调用接口。权限中断时清除上次调用的证据和引用。覆盖状态为 `partial` 时，提示结果只涵盖当前已核验数据的一部分。

服务端每次调用校验项目、用户源权限和功能权限，并在交付结果前再次检查。权限无法验证时返回 `ErrAccessDenied`，错误结果没有可消费的证据。集成完成前，mock 仅用于测试。
