# Issue #13 项目记忆与授权复用

## 接口

所有路由使用现有登录会话和 `X-Workbench-Project`。省略项目头时按工作台默认项目处理。JSON 写请求沿用 Origin 和 Content-Type 检查。记忆响应使用 `private, no-store`。

| 方法 | 路径 | 行为 |
| --- | --- | --- |
| GET | `/api/memory/project` | 返回当前用户有权读取的最近 20 条记忆 |
| POST | `/api/memory/project` | 用 `kind` 和 `sources` 创建候选 |
| GET | `/api/memory/project/{id}` | 重新核验来源后读取指定版本 |
| PUT | `/api/memory/project/{id}` | 项目管理员按 `version` 修订并回到候选状态 |
| POST | `/api/memory/project/{id}/confirm` | 项目管理员按 `version` 确认当前候选 |
| DELETE | `/api/memory/project/{id}` | 项目管理员按 `version` 撤销并清除正文 |
| GET / POST | `/api/memory/personal` | 本人查看或新建个人记忆 |
| PUT / DELETE | `/api/memory/personal/{id}` | 本人按 `version` 编辑、禁用或删除 |
| POST | `/api/memory/reuse/insights` | 按 AI 洞察权限读取可信记忆及已授权资料 |
| POST | `/api/memory/reuse/config-center` | 按当前项目和功能权限读取同类证据 |
| GET | `/api/memory/audit` | 项目管理员查看最近 500 条事件和按功能累计的 Token 用量 |

项目候选类型为 `resolution`、`decision` 或 `acceptance`。来源格式为 `{kind, source_id, record_id?}`。清单和会话要求记录 ID。省略 `text` 时用授权来源生成抽取式候选。显式提供时，每个段落必须能在某个依赖源定位。修订保留原依赖，且需要再次审核。每次读取都重查全部依赖并比对版本与可见字段。撤权、删除、版本变化和核验失败使依赖不可用。草稿、术语和常用字段的个人类型为 `draft`、`terminology` 和 `common_field`。保存时可指定 `disabled` 和 `ttl_seconds`。TTL 为零表示无到期时间。到期立即不再返回，后续个人写入会回收过期正文。

两个平台端点接收 `{query, limit}`，仅返回授权资料和可信项目记忆。客户端无法覆盖功能名、用户或项目。审计仅记录元数据。平台可用服务层 `RecordUsage` 提交模型实测输入和输出 Token 数。

## 集成依赖

- 启动时通过 `ConfigureProjectMemory(factory, screen)` 注入 A 的授权检索构造函数和可信内容分类器。构造函数收到实际请求所属的 `*WorkbenchService`，D 为每个项目服务复用一个检索实例。A #17 提供的 `NewKnowledgeSearcher(MemoryKnowledgeFeature)` 可用于清单来源。若调用方已持有支持项目路由的统一网关，可用 `ConfigureMemory(gateway, screen)`。任一依赖缺失时，记忆内容读写与复用返回 503，撤销和删除仍可操作。
- 统一授权网关在功能鉴权后，可通过 `MemorySourceCatalog` 取得项目注册引用，再通过 `ReadMemorySource` 实时核验本人权限和内容分类，组装 A 的快照及引用。目录只列项目全局工作区关联的新版 DOCX 和 Wiki Docx 节点、支持格式的项目背景、当前项目群会话根消息。已知会话回复可由读取适配器验证，自动发现目前限于根消息。适配器不写入来源索引。DOCX 和 Wiki 底层文档在读取正文前后比对文档标识及版本，版本变化即使正文相同也会使旧衍生记忆失效。
- A 的生产来源注册、可信内容分类器、平台调用方及真实飞书联调留在集成分支。待 A 的 #17 进入集成分支后，对齐 D 的提交基线，保留 A 的正式契约及 `FirstPageOnly` 定义。
- 当前契约的查询只支持按来源过滤。D 按来源成组回查，在最多 100 条授权命中中确认精确记录 ID。复用时原始证据和衍生文本使用同一轮来源回查。超出范围的记录无法复用，需统一网关提供服务端精确记录过滤。
- 记忆文件仅持久化生命周期版本、已通过分类的记忆正文、来源引用以及审计元数据。没有额外搜索索引或原始文档缓存。管理端项目记录保留当前版本和审计历史，旧正文不保留。

## 验证与回滚

```sh
go test ./... -run '^TestMemory' -count=1
go test -race ./api ./service -run '^TestMemory' -count=1
go test ./config ./model ./storage ./knowledge
go test ./...
```

当前测试环境禁止绑定回环 TCP。全仓命令在与基线相同的既有 `httptest.NewServer` 测试处失败。新增测试使用进程内 HTTP 请求或受控传输，无需监听端口。外部飞书账户和集成平台未做实网联调。

停止注入网关和分类器可关闭读取与写入，个人删除及项目撤销仍可操作。代码回滚时撤销本分支的记忆实现提交。数据文件位于应用数据目录的 `memory/`，可按现有备份和保留流程处理。
