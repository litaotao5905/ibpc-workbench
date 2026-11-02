# iBPC 开发工作台 r6：会话列表标题显示长度

基线：r5（26220a8「[AI-FIX]会话图片代理显示、富文本渲染与各类消息解析补齐」）

## 根因
1. 后端 feishu/im.go 从群话题根消息提取标题时硬截断 20 字；话题标题带「【DEV-003】」前缀，正文只剩十来个字。
2. 前端标题单行省略，且与时间同一行，可用宽度约 165~190px。

## 改动
- feishu/im.go：新增 clipTopicTitle，入库上限 80 字（超出加「…」），替换 post/text/file 三处 20 字截断。
- feishu/im_test.go：TestExtractTopicTitle_NotClippedAt20。
- web/style.css：标题最多两行（line-clamp），独占整行；侧栏 280→304px（≤1366px 时 256→280px）；发送人名过长可省略。
- web/app.js：时间移到第二行右侧；会话页头标题加悬停全文。列表标题原本已有悬停全文。
- 未改：发起会话时「会话主题 ≤20 字」的输入限制（index.html maxlength、handler.go、workbench.go、im.go DispatchTaskTopic）。

## 合入
git apply r6.patch   # 或用 full-files/ 覆盖同名文件
gofmt -l . ; go vet ./... ; go test -race ./...
GOOS=linux go build -o ibpc-workbench-linux . ; docker compose up -d --build

## 验证
- 已有会话的标题要等下一次群话题同步（或手动点刷新/同步）后才会更新为完整标题，存量数据不需要迁移。
- 浏览器强制刷新（Cmd+Shift+R）后看左侧列表：长标题最多两行显示，超出时显示省略号，悬停可看全文。
