# iBPC 开发工作台 (iBPC Dev Workbench)

> 基于 Go 语言的现代化开发管理与智能协同平台。深度整合**飞书多维表格**与**飞书「iBPC呆呆鸟群」**，打造一站式研发效能与 AI 协同工作台。

---

## 🌟 核心特性

1. **个人专属开发机与 Git 凭据安全管理（新增）**
   - **按人保存的个人环境画像**：每位成员（含管理员）独立保存自己的专属开发机（IP/Port/Username/Password/WorkDir）与 Git 代码仓凭据（RepoURL/Username/Token/Branch），互不可见、互不覆盖。
   - **私密云文档加密单向授权**：发起任务时，工作台自动将个人开发机与 Git 凭据打包生成飞书 Docx 云文档，**彻底关闭公开链接分享（`link_share_entity: "closed"`），且仅向呆呆鸟机器人单向授权 View 权限**。群内全员无权查看，严格保障主机与代码仓安全。

2. **飞书多维表格（Bitable）双向对接**
   - **后台灵活配置**：多维表格 `app_token`、`table_id`、`view_id` 及字段动态映射全部支持在后台 `config.yaml` 或 Web 界面实时配置。代码分发时附带脱敏模板 `config.example.yaml`。
   - **和我相关的开发项**：支持按当前开发者姓名（如“李涛涛”）或飞书 OpenID 自动过滤分配给自己的开发任务，亦可一键切换“全部任务”。
   - **双向数据同步**：支持从多维表格拉取最新需求，并在工作台修改状态时一键写回多维表格对应记录。

3. **直连飞书「iBPC呆呆鸟群」发起群话题**
   - **标准化开发编号**：一键将开发任务发起为飞书群话题帖子，严格带上规范的【开发编号】（如 `iBPC-DEV-2026-001`）、所属模块、任务名称、需求详情、私密授权文档链接并自动 `@呆呆鸟`。
   - **多话题/多会话关联架构（One Task → Multi-Conversations）**：
     - 一个开发任务往往涉及方案设计、接口联调、缺陷修复等不同协同分支。
     - 支持为单个开发任务创建**多个独立的关联会话**（每个会话对应群内一个独立话题），并在界面上通过 Tab 栏自由切换，彻底理清会话脉络。

4. **敏捷开发任务状态管理**
   - 支持任务全生命周期流转：`待开发 (Pending)` ➔ `进行中 (In Progress)` ➔ `联调中 (Review)` ➔ `已完成 (Done)` ➔ `已挂起 (Blocked)`。
   - 状态变更后，系统自动向关联会话追加流转事件通知，并同步更新多维表格看板。

5. **沉浸式对话协同（复刻网页呆呆鸟体验）**
   - 内置对话消息流，支持 Markdown 富文本渲染、代码高亮、卡片样式以及呆呆鸟思考过程折叠展示。
   - 支持实时对话、快捷指令（一键请求架构设计、生成 Go 代码、编写单元测试、Git 分支检查）。
   - **内置仿真器（Simulator Mode）**：脱机或飞书未配好时自动启用结合个人开发机画像的呆呆鸟研发助手模拟器，保证开箱即用、代码分发即可运行！

---

## 📁 目录结构

```
ibpc-workbench/
├── cfg/config.yaml           # 运行配置文件（支持界面动态保存；Docker 挂载 cfg/ 目录）
├── config.example.yaml       # 代码分发配置模板（带完整注释）
├── main.go                   # 入口文件（服务引导、自动拉起浏览器）
├── Makefile                  # 一键编译与跨平台交叉打包脚本
├── config/                   # 配置加载与脱敏
├── model/                    # Task / Conversation / Message / DeveloperProfile
├── storage/                  # 本地原子持久化存储引擎
├── feishu/                   # 飞书开放平台集成
│   ├── client.go             # Token 自动续期与 HTTP 客户端
│   ├── bitable.go            # 多维表格搜索、映射与状态回写
│   ├── drive_secure.go       # 私密不公开云文档与机器人单向授权
│   ├── im.go                 # 飞书群话题发起与回复接口
│   └── simulator.go          # 结合开发机环境的呆呆鸟协同仿真引擎
├── service/                  # 核心业务调度层
├── api/                      # RESTful 接口与 Webhook 处理
└── web/                      # 嵌入式前端资源（单二进制交付，零静态依赖）
    ├── index.html            # 工作台主界面（桌面与手机共用）
    ├── login.html            # 飞书登录页
    ├── style.css             # 桌面布局
    ├── mobile.css            # 手机竖屏布局（窄屏才生效）
    ├── mobile.js             # 手机导航、会话切换与键盘避让
    └── app.js                # 前端交互与实时轮询
```

---

## 🚀 快速启动

```bash
cd /Users/litaotao/.gemini/antigravity/scratch/ibpc-workbench

# 1. 复制配置文件 (首次运行可直接用默认配置)
mkdir -p cfg && cp config.example.yaml cfg/config.yaml

# 2. 直接启动服务 (会自动在浏览器打开 http://127.0.0.1:8099)
go run .

# 离线模拟模式（登录页会出现「离线模拟登录」，以种子管理员进入）：
go run . -mock
```

---

## 手机访问

登录页 `/login` 和主工作台 `/` 是同一套页面。屏幕宽度大约在 820px 及以下（含手机竖屏，以及横过来的手机）会换成手机布局：底部三个入口是「开发清单」「开发会话」「个人配置」，顶部显示当前登录姓名、角色和开发机，并可以退出。桌面宽度仍是原来的左侧图标栏，飞书登录会话和 admin / member 权限不变。

手机上可以完成这些日常操作：

- 飞书登录、退出，查看自己是管理员还是成员，以及个人授权是否有效
- 按「和我相关 / 全部」浏览开发清单，搜索、筛选、修改开发状态，进入该项的会话
- 查看话题、收发消息、使用快捷指令、新建会话
- 保存自己的开发机与 Git，完成飞书个人授权（OAuth 或粘贴令牌）

「字段映射」和「成员管理」只在桌面端编辑。手机上会提示改到电脑操作，避免在小屏里填一长串管理表单。

**本机 OrbStack / `go run`（端口 8099）**

Compose 把端口绑在回环地址，手机访问不到 `127.0.0.1`。在跑服务的电脑上用浏览器设备模式打开：

- http://127.0.0.1:8099/login

要用真机连这台电脑时，临时改成对局域网监听（不要把带密钥的端口长期暴露在公网）：

```bash
go run . -addr 0.0.0.0:8099 -open=false
```

手机浏览器访问 `http://<电脑局域网 IP>:8099/login`。Docker 则把 `docker-compose.yml` 里的 `127.0.0.1:8099:8099` 临时改成 `8099:8099`。配置必须挂载目录 `./cfg:/app/cfg`，不要把单个 `config.yaml` 文件 bind 到容器里（保存时原子替换会 device busy）。

**线上**

- https://ibpc.hand-drive.cn/login

手机浏览器直接打开即可。飞书回调仍是配置里的 `/api/feishu/oauth/callback`，本机与线上地址不要改路径：

- 本机：`http://127.0.0.1:8099/api/feishu/oauth/callback`
- 生产：`https://ibpc.hand-drive.cn/api/feishu/oauth/callback`

---

## 飞书登录与成员权限

控制台必须先登录。会话存在本机 `data/workbench_store.json`，cookie 名 `ibpc_session`（HttpOnly），绑定飞书 `open_id`。角色只有两种：`admin`、`member`。

- **管理员**可以添加、调整角色、移除成员，并修改飞书应用、群、OAuth 回调和多维表格等租户配置。
- **成员**可以使用工作台，保存自己的开发机 / Git，绑定自己的个人 `user_access_token`。不能改租户配置，也不能管理成员。
- 群消息、话题回复、私密云文档仍以**当前登录用户的个人身份**发送（未做个人授权时会提示去授权）。多维表格等在已有个人令牌时沿用个人身份，否则使用应用 `tenant_access_token`。
- 个人令牌按 `open_id` 分开保存。原来的「个人配置 → 飞书个人授权」（OAuth 或手动粘贴）仍然可用，回调还是 `/api/feishu/oauth/callback`，用 `state` 区分「登录」和「绑定个人令牌」。「解除授权」只删除登录人自己的令牌。

**个人数据按人保存**：开发机 / Git 画像和私密云文档记录都按 `open_id` 存在 `data/workbench_store.json`（`dev_profiles`、`dev_docs`），每个人只读写自己的那份；「个人配置」页、`/api/config` 的 `developer` 字段、`/api/dev-doc` 都只作用于登录人，管理员也不能代别人保存。成员读取 `/api/config` 时拿不到飞书应用、群、多维表格等租户配置，也看不到别人的开发机与 Git 信息。

**从旧版升级**：旧版的开发机 / Git 画像是 `cfg/config.yaml` 里一份全局的 `developer` 段，多人使用时被不同的人先后改写过，里面的内容已经分不清属于谁，所以**新版不迁移它**：升级后每个人在「个人配置」里自己填写开发机与 Git（密码 / Token 也要重新填）。旧的单条私密文档记录同样作废（启动日志会打印文档地址），请到飞书云空间手动删除旧文档。`config.yaml` 里的 `developer` 段不再被读取，请删除其中残留的密码和 Token，并更换这些凭据。**升级前请先备份 `data/` 和 `cfg/`。**

**种子管理员**在第一次启动时写入，Open ID 固定为 `ou_addef40d53fdd4b54cd6011bbe9cc01c`（李涛涛），角色锁定为 admin，不能移除或降级。旧 ID `ou_c43348da78d122f43dc21302b938e30f` 已停用：如果数据里它还是管理员，启动时会降为成员，也不能再被设成管理员。其他同事要由管理员在「个人配置 → 成员管理」里加上他们的 Open ID 之后才能登录。

**重定向 URL** 必须与 `feishu.oauth_redirect_uri`（或环境变量 `FEISHU_OAUTH_REDIRECT_URI`）逐字一致，并登记到飞书开放平台「安全设置 → 重定向 URL」。本仓库会用到的两个地址：

- 本机：`http://127.0.0.1:8099/api/feishu/oauth/callback`
- 生产：`https://ibpc.hand-drive.cn/api/feishu/oauth/callback`

同一套部署只使用配置里的那一个。两套环境都要登录时，把两个 URL 都加进白名单。应用还需开通个人授权用到的 scope（`offline_access`、`bitable:app`、`im:message`、`im:message.send_as_user` 等，见 `config.example.yaml`）。

长期以 GitHub 仓库为准（本地 Mac 树从 GitHub 拉取）。仓库建好后：

```bash
git remote add github https://github.com/litaotao5905/ibpc-workbench.git
git push -u github main
```

若远程名或默认分支不同，把 `github` / `main` 换成实际名称。`cfg/config.yaml`（及根目录遗留的 `config.yaml`）和 `data/` 不会进 Git。Docker 须挂载配置**目录** `./cfg:/app/cfg`，勿把单个 `config.yaml` 文件 bind 到 `/app/config.yaml`（原子 rename 会 device busy）。

---

## 🧪 自动化测试

```bash
make test
# 或执行
go test -race -v ./...
```
