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

- 应用组装时通过 `WorkbenchService.ConfigureMemory` 注入 A 的真实 `knowledge.Searcher` 和可信内容分类器。前者接收当前项目、用户和固定功能，后者必须对精确正文作肯定判断。未配置时，共享检索返回不可用，未知内容无法写入。测试 mock 仅存在于测试文件。
- A 的来源授权层可调用 `ReadMemorySource` 获取当前用户的来源投影。支持项目全局工作区关联的新版飞书云文档和 Wiki Docx 节点、项目背景 Markdown / DOCX / PDF、项目群会话内的单条纯文本消息。适配器要求用户个人授权、实时远端核验和当前项目关联，不写入来源索引。A 需在统一网关登记这些来源类型并负责最终重查，随后才能真实联调。生产组装及现有洞察与配置中心调用方的接线留在集成分支。
- A 当前公开契约仅支持按来源过滤。D 重新读取单个来源，并在最多 100 条命中中寻找精确记录 ID；缺少命中就拒绝该依赖。大清单需 A 提供服务端精确记录过滤。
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
