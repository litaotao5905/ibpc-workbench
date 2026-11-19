# Issue #13 项目记忆与授权复用

## 接口

所有路由使用现有登录会话和 `X-Workbench-Project`。省略项目头时按工作台默认项目处理。JSON 写请求沿用 Origin 和 Content-Type 检查。记忆响应使用 `private, no-store`。

| 方法 | 路径 | 行为 |
| --- | --- | --- |
| GET | `/api/memory/project` | 返回当前用户有权读取的最近 20 条记忆 |
| POST | `/api/memory/project` | 用 `kind` 和 `sources` 创建候选 |
| GET | `/api/memory/project/{id}` | 重新核验来源后读取指定版本 |
| GET | `/api/memory/project/{id}/sources` | 读取当前可见版本的来源 ID、版本和经核验的引用链接 |
| PUT | `/api/memory/project/{id}` | 项目管理员按 `version` 修订并回到候选状态 |
| POST | `/api/memory/project/{id}/confirm` | 项目管理员按 `version` 确认当前候选 |
| DELETE | `/api/memory/project/{id}` | 项目管理员按 `version` 撤销并清除正文 |
| GET / POST | `/api/memory/personal` | 本人查看或新建个人记忆 |
| PUT / DELETE | `/api/memory/personal/{id}` | 本人按 `version` 编辑、禁用或删除 |
| POST | `/api/memory/reuse/insights` | 按 AI 洞察权限读取可信记忆及已授权资料 |
| POST | `/api/memory/reuse/config-center` | 按当前项目和功能权限读取同类证据 |
| GET | `/api/memory/audit` | 项目管理员查看最近 500 条事件和按功能累计的 Token 用量 |

项目候选类型为 `resolution`、`decision` 或 `acceptance`。来源格式为 `{kind, source_id, record_id?}`。清单和会话要求记录 ID。省略 `text` 时用授权来源生成抽取式候选。显式提供时，每个段落必须能在某个依赖源定位。修订保留原依赖，且需要再次审核。每次读取都重查全部依赖并比对版本与可见字段。撤权、删除、版本变化和核验失败使依赖不可用。草稿、术语和常用字段的个人类型为 `draft`、`terminology` 和 `common_field`。保存时可指定 `disabled` 和 `ttl_seconds`。TTL 为零表示无到期时间。到期立即不再返回，后续个人写入会回收过期正文。

两个复用端点接收 `{query, limit}`，先校验当前用户的飞书个人授权。失效时返回 HTTP 403。复用优先按可信记忆的 `Dependencies` 实时核验来源和版本，同一来源在批次内合并核验。无可复用的可信记忆时，最多使用 900 毫秒发现清单、已绑定文档和项目背景。Wiki 空间节点在独立的来源发现流程中分页，最多 5 页、80 个节点和 750 毫秒。

`sources_unverified=true` 表示部分候选来源或版本核验失败。响应省略无法核验的证据及依赖它们的记忆。`knowledge_coverage=partial` 表示知识发现没有覆盖完整范围。`partial` 保留为两种状态的汇总。引用接口沿用对应记忆版本的可见性和来源权限。审计仅记录元数据，平台可用服务层 `RecordUsage` 提交模型实测输入和输出 Token 数。

## 集成依赖

- 启动时通过 `ConfigureProjectMemory(factory, screen)` 注入 A 的授权检索构造函数和可信内容分类器。构造函数收到实际请求所属的 `*WorkbenchService`，D 为每个项目服务复用一个检索实例。A #17 提供的 `NewKnowledgeSearcher(MemoryKnowledgeFeature)` 可用于清单来源。若调用方已持有支持项目路由的统一网关，可用 `ConfigureMemory(gateway, screen)`。任一依赖缺失时，记忆内容读写与复用返回 503，撤销和删除仍可操作。
- 功能鉴权后，统一网关应把完整 `knowledge.Scope` 传给 `MemorySourceCatalogScoped`，按 `SourceTypes` 和 `SourceIDs` 获取项目注册引用。返回的 `partial` 对应 Wiki 目录覆盖不完整。快照和引用仍须经 `ReadMemorySource` 实时核验本人权限和内容分类。`MemorySourceCatalog` 保留原签名，适用于需要完整目录的调用。统一授权网关的范围下推、快照调度、AI 洞察及配置中心的调用由集成分支接线。
- Wiki 支持项目全局空间和已绑定节点的子树。空间使用 `space_id`，单条引用使用 Wiki 节点 token。目录仅发现可作为正文来源的新版 DOCX，非 DOCX 节点仍可用于遍历子级。全量发现按当前操作者身份分页，每次目录调用最多读取 64 页、深入 32 层。指定 Wiki ID 直接查节点和所属路径。请在飞书实机验收中核验空间接口和原有 OAuth 授权。
- Wiki 和独立 DOCX 在读取正文前后比对文档标识与版本。Wiki 另校验当前节点、空间或祖先绑定。任何无法核实的来源都不会返回证据。底层修订变化会刷新对应来源摘要，即使正文一致也会使旧衍生记忆失效。现有索引可复用摘要未变化的条目，正文访问仍经飞书实时核验。项目背景和当前群会话根消息继续通过来源适配器发现。
- 当前契约的查询只支持按来源过滤。D 按来源成组回查，在最多 100 条授权命中中确认精确记录 ID。复用时原始证据和衍生文本使用同一轮来源回查。超出范围的记录无法复用，需统一网关提供服务端精确记录过滤。
- 记忆文件仅持久化生命周期版本、已通过分类的记忆正文、来源引用以及审计元数据。没有额外搜索索引或原始文档缓存。管理端项目记录保留当前版本和审计历史，旧正文不保留。

## 验证与回滚

```sh
go test ./... -run '^TestMemory' -count=1
go test -race ./api ./service -run '^TestMemory' -count=1
go test ./config ./model ./storage ./knowledge
go test ./...
```

回归覆盖 260 条会话的项目中指定来源查询、Wiki 根分页和子节点、原文权限撤销、文档修订、候选确认与修订、已授权引用，以及复用返回前的二次核验。测试使用进程内 HTTP 请求或受控传输。真实飞书空间和两处平台调用须在集成后复验。

停止注入网关和分类器可关闭读取与写入，个人删除及项目撤销仍可操作。代码回滚时撤销本分支的记忆实现提交。数据文件位于应用数据目录的 `memory/`，可按现有备份和保留流程处理。
