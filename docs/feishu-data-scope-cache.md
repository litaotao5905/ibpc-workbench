# 飞书多维表格用户数据范围权限缓存：安全修复与联调手册

> 修复分支：fix/feishu-user-scope-cache
>
> 基线：feat/ai-project-insights-v1（包含 AI 洞察一期）
>
> 目的：不再把管理员已同步的项目共享缓存直接返回给其他用户；所有交互式清单数据、清单明细及 AI 指标必须以当前登录人飞书身份取得的数据为准。
>
> **尚未进行真实企业飞书行/列权限联调；必须完成本手册第 5 节后才能部署到生产。**

## 1. 可行性调查与证据

官方 API 资料：

- https://open.feishu.cn/document/server-docs/api-call-guide/calling-process/get-access-token — user_access_token 的可读写数据范围由本人数据权限决定。
- https://open.larksuite.com/document/server-docs/docs/bitable-v1/bitable-overview — Bitable List Records 支持 user_access_token。
- https://open.feishu.cn/document/docs/bitable-v1/faq?lang=zh-CN — 开启高级权限后，调用身份权限不足会导致查询记录为空或权限错误。

因此可以使用个人令牌**直接向飞书查询本人可见的行与字段**，并将查询结果当作短效的权限快照。飞书高级权限规则本身不应在 iBPC 内完整复刻。

注意：以上是官方 API 能力验证，不是企业实际高级权限配置的端到端实测。飞书接口是否完全执行你们企业特定的行/列权限，必须在有不同权限的两名真实飞书用户下验证。

## 2. 设计方案

### 2.1 数据与缓存分离

- 原有项目级同步缓存继续用于内部后台同步、持久化及管理员维护；绝不在生产模式下用于普通页面或 AI 回答的数据兜底。
- 交互式读取统一调用 ListDataForViewer：取得登录 open_id 的个人授权，以该令牌向飞书拉取该表的用户可见字段与记录。
- 按（项目 Service 实例、open_id、list_id、源表标识、个人授权令牌指纹）独立存放在内存，成功结果的 TTL 为 120 秒。
- 缓存中存放用户当时实际拿到的记录/字段快照，读取时进行深拷贝；不使用管理员行集合减去简单过滤条件的方式伪造权限。
- 相同用户、相同清单的并发查询只允许一个实际刷新，其余请求等候刷新。
- 缺少个人令牌、令牌无效、飞书报错、字段定义不可获取时一律拒绝，**不使用 tenant_access_token 和项目共享缓存兜底**。
- 成员主动“同步”只刷新自己的用户快照，不再覆盖后台共享缓存。
- 系统管理员的交互式业务数据同样按本人飞书令牌读取；模拟测试模式保留原有假数据，以兼容现有测试。

### 2.2 数据返回及调用点

| 读取入口 | 保护措施 |
|---|---|
| GET /api/lists | 普通用户只可列出当前飞书用户能够读取的清单；原始表 token 和 SourceURL 隐藏 |
| GET /api/lists/{id}/data | 返回本人飞书权限下的记录和字段；管理员也使用本人权限 |
| GET /api/lists/{id} | 必须先验证本人可读取，成员隐藏数据源原始 token |
| GET /api/list-items | 各清单条目均来自本人授权的数据快照 |
| GET /api/bitable/fields | 使用本人可见字段过滤开发清单元数据 |
| POST /api/lists/{id}/sync | 真实模式下仅刷新本人视图，避免覆盖项目共享缓存 |
| POST /api/lists/{id}/records/{id} | 验证当前本人能读取该行和修改的字段，响应剔除不可见字段 |
| POST /api/lists/{id}/records | 验证可见字段后创建；实际编辑权限仍由飞书写入接口判定 |
| POST /api/tasks-dispatch | 以本人令牌取源记录，只将可见字段构成的话题摘要发往群中 |
| POST /api/conversations/{id}/binding | 绑定前验证本人可见记录并使用可见标题 |
| POST /api/lists/{id}/ai-assist | 旧版清单 AI 辅助仍基于共享字段，真实模式下暂时拒绝普通成员，避免泄漏 |
| POST /api/insights/chat | 使用当前用户可见的各表记录构建指标和搜索，禁止从项目共享缓存获取数据 |
| GET /api/feishu/data-scope-check | 新增本人权限诊断：实际强制向飞书刷新，返回可见数量、字段名与前 100 条记录 ID，不返回单元格值 |

### 2.3 AI 洞察

对用户 A 可见 20 条、用户 B 可见 80 条的表：
- A 的完成率由 A 的 20 条计算，不得用 100 条的全量统计。
- B 的完成率按 B 自己可见的行计算。
- AI 不能通过猜测 list_id 获取其他项目或表的数据。
- 在尚未验证来源权限映射之前，非系统管理员的 AI 洞察暂不纳入共享飞书会话全文和项目背景附件，以免新增权限旁路。
- 即使一个人在 iBPC 有项目管理员角色，飞书数据表的实际可读行列仍以其本人 user_access_token 查询结果为准。

## 3. 代码交付

新增：
- service/viewer_scope.go：身份强校验、本人短期快照、内存缓存、并发刷新、敏感操作源验证。
- service/viewer_scope_test.go：两用户不同记录及字段、缓存隔离、拒绝及失效测试。
- api/viewer_scope.go：统一授权错误、本人数据范围验证接口。

改动：
- service/workbench.go、service/insights.go
- api/lists.go、api/list_records.go、api/handler.go、api/insights.go
- model/types.go
- .github/workflows/insights-ci.yml

## 4. 运行与配置

不需要额外数据库。原来项目同步的数据不会删除；新增的成员缓存默认仅驻留进程内存，不持久化个人令牌或源表权限策略副本。

本修复会增加以用户身份访问飞书的 API 次数。初次访问各清单可能慢于原本直接读项目缓存，命中 2 分钟有效期后会加速；用户越多、表越多，飞书 API 额度和 actorMu 锁竞争越值得监测。

离线模拟模式不代表安全策略通过真实验证，不能用于评估飞书高级权限有效性。

## 5. 真正企业飞书验证：部署前必做

在独立测试实例创建或选取一张开启高级权限的飞书多维表格，至少有以下数据：
- 用户 A：只允许查看部分记录、部分字段。
- 用户 B：能查看不同/更多的记录与字段。
- 同一个项目中，A 与 B 都是 iBPC 成员。
- 各账号通过飞书 OAuth 登录 iBPC，且已获得所需 bitable:app:readonly / 用户授权。

分别用本人已登录 iBPC 的浏览器请求（不要共用 Cookie）：

    GET /api/feishu/data-scope-check?list_id=dev
    X-Workbench-Project: <当前测试项目ID>

成功返回字段示例：

    {
      "code": 0,
      "data": {
        "list_id": "dev",
        "visible_record_count": 20,
        "visible_field_names": ["标题", "状态"],
        "sample_record_ids": ["rec..."],
        "sample_truncated": false,
        "source": "feishu_user_access_token",
        "identity": "current_user_only"
      }
    }

**通过标准**：
1. A、B 返回的真实可见行和字段与各自在飞书界面中的有效权限完全一致。
2. 拿 A 的浏览器直接请求 /api/lists/dev/data，不含 B 独有的记录或字段。
3. A、B 的 AI 洞察统计不使用对方或全量管理员数据。
4. 撤销 A 的飞书权限后：强制验证接口立即不能再返回 A 已撤权记录；普通缓存接口在最多 2 分钟 TTL 后不能再看到。
5. 删除 A 的个人 OAuth、让令牌过期或飞书接口返回 403：API 返回 401/403，不能出现管理员缓存数据。
6. 不同项目之间不能串缓存；修改清单对应的原始 app_token/table_id/view_id 后缓存不能跨源复用。
7. 联调清单创建、编辑、话题发起及绑定，任何返回字段/首帖内容不得包含飞书未授权的值。

**如果发现 API 对某种高级权限不按预期过滤（特别是字段或条件记录）**：停止生产发布，不应只依赖这一缓存；需要另建经过验证的飞书 ACL 规则解析或在用户权限无法确认时拒绝数据访问。不要把“接口可调用”当作“权限完全继承”。

## 6. 自动化检查

    go test ./...
    go test -race ./...
    node --check web/app.js
    node --check web/insights.js

GitHub Actions 工作流：AI Project Insights checks。Synthetic mock 用于证明我们自己的缓存隔离实现，不代替真实飞书高级权限联调。

## 7. 暂未覆盖及风险

- 现有飞书群话题本身、消息附件、媒体代理等**不是多维表格数据缓存**，未完全重构为飞书逐条授权范围；AI 对非系统管理员主动屏蔽其中的会话文本与背景文件。
- 本实现目前不复制飞书高级权限自定义角色规则，也不能提供毫秒级撤权一致性；2 分钟 TTL 是安全与性能的折中。极高敏感数据需要关闭缓存或每次实时验证。
- 旧版清单 AI 辅助对普通成员暂时阻断，待其改造为可见字段上下文后再开放。
- 应核查实际项目成员对飞书群的权限、附件访问控制、日志与备份保护；它们属于独立安全工作项。
- 若企业数据不能交给当前配置的 AI 提供商，则不能给真实项目开启 AI 洞察。

## 8. 部署建议

1. GitHub 拉取 fix/feishu-user-scope-cache（该分支包含 AI 洞察第一期全部代码）。
2. 独立测试部署，备份配置与所有项目数据。
3. 先执行上述自动化测试，再完成至少两个飞书真实用户的高级权限范围对比。
4. 在源权限确实继承且没有高风险字段泄漏的前提下，才进行生产部署。
5. 生产部署前记录原 commit、镜像、配置与备份；发现异常可回滚，不合并 main、不覆盖生产。

状态：**GitHub 代码实现和模拟测试不代表已在企业飞书环境完成权限验收。**
