package feishu

import (
	"fmt"
	"math/rand"
	"strings"
	"time"

	"ibpc-workbench/model"
)

type Simulator struct{}

func NewSimulator() *Simulator {
	return &Simulator{}
}

// GenerateReply 模拟呆呆鸟对用户发言的智能研发协同响应（结合开发机与Git配置）
func (s *Simulator) GenerateReply(task *model.Task, conv *model.Conversation, userPrompt string, dev *model.DeveloperProfile) *model.Message {
	now := time.Now()
	taskCode := "GENERAL"
	taskTitle := "通用协同"
	taskModule := "通用模块"
	if task != nil {
		if task.Code != "" {
			taskCode = task.Code
		}
		if task.Title != "" {
			taskTitle = task.Title
		}
		if task.Module != "" {
			taskModule = task.Module
		}
	}

	convID := ""
	if conv != nil {
		convID = conv.ID
	}

	msg := &model.Message{
		ID:             fmt.Sprintf("msg_sim_%d", now.UnixNano()),
		ConversationID: convID,
		TaskCode:       taskCode,
		SenderType:     "bot",
		SenderName:     "呆呆鸟",
		SenderAvatar:   "https://s1-imfile.feishucdn.com/static-resource/v1/v3_0013i_62c3c241-fd87-4e38-be56-05b699bf1b2g~?image_size=100x100&cut_type=&quality=&format=jpeg&sticker_format=.webp",
		MsgType:        "interactive",
		IsCard:         true,
		CardTemplate:   "blue",
		CreatedAt:      now,
	}

	serverHost := "127.0.0.1"
	gitBranch := "main"
	workDir := "/workspace"
	devName := "开发者"
	repoURL := "（未配置）"

	if dev != nil {
		if dev.Server.Host != "" {
			serverHost = dev.Server.Host
		}
		if dev.Git.Branch != "" {
			gitBranch = dev.Git.Branch
		}
		if dev.Server.WorkDir != "" {
			workDir = dev.Server.WorkDir
		}
		if dev.DeveloperName != "" {
			devName = dev.DeveloperName
		}
		if dev.Git.RepoURL != "" {
			repoURL = dev.Git.RepoURL
		}
	}

	p := strings.ToLower(userPrompt)
	switch {
	case strings.Contains(p, "测试") || strings.Contains(p, "test") || strings.Contains(p, "单测"):
		msg.Thinking = fmt.Sprintf("读取开发机 [%s] 与目标分支 [%s]，规划自动化测试用例。", serverHost, gitBranch)
		msg.Content = fmt.Sprintf(`🤖 **呆呆鸟研发助手 - 单元测试方案**

🔒 **安全环境校验**：已通过私密云文档读取您的专属开发机环境 `+"`%s`"+`，当前工作区目录：`+"`%s`"+`。

针对任务 【%s】（开发编号：%s），推荐以下自动化测试实现：

`+"```go"+`
func TestTaskProcessing_Success(t *testing.T) {
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()

    req := &TaskPayload{
        TaskCode: "%s",
        Module:   "%s",
    }

    result, err := ProcessTask(ctx, req)
    if err != nil {
        t.Fatalf("预期成功但返回错误: %%v", err)
    }

    if result.Status != "done" {
        t.Errorf("状态不匹配，期望 done，实际 %%s", result.Status)
    }
}
`+"```"+`

> 💡 建议在您的开发机终端（`+"%s"+`）直接运行：`+"`go test -race -count=1 ./...`"+`。`,
			serverHost, workDir, taskTitle, taskCode, taskCode, taskModule, serverHost)

	case strings.Contains(p, "git") || strings.Contains(p, "分支") || strings.Contains(p, "拉取") || strings.Contains(p, "提交"):
		msg.Thinking = fmt.Sprintf("通过私密授权云文档获取 Git 访问凭据，校验分支 %s 状态。", gitBranch)
		msg.Content = fmt.Sprintf(`🤖 **呆呆鸟 - Git 代码仓联动**

已安全获取您的 Git 私密鉴权信息，当前同步状态：
- **目标代码仓**：%s
- **工作分支**：%s
- **开发主机**：%s (%s)

`+"```bash"+`
# 建议在开发机执行同步命令：
git fetch origin %s
git checkout %s
git pull --rebase origin %s
`+"```"+`
凭据已安全保存在私密信封中，未在群聊泄露任何 Token 或密码。`,
			repoURL, gitBranch, serverHost, workDir, gitBranch, gitBranch, gitBranch)

	case strings.Contains(p, "设计") || strings.Contains(p, "架构") || strings.Contains(p, "方案") || strings.Contains(p, "接口"):
		msg.Thinking = "拆解模块职责，定义清晰的数据边界与高内聚接口结构。"
		msg.Content = fmt.Sprintf(`🤖 **呆呆鸟研发助手 - 架构与技术方案**

关于协同主题 `+"`%s`"+` 的实现方案建议：

1. **核心流程拆解**：
   - 数据接入层：负责飞书多维表格与工作台的双向数据解析与防抖缓存；
   - 协同调度层：维护单一任务与多个群会话（Conversation）的聚合映射；
   - 凭据隔离层：开发机 SSH 与 Git 凭据均通过关闭公开分享的私密云文档单向传输。
2. **容错保障**：
   - 面对高并发请求，使用 Go Channel 与协程池控制并发粒度；
   - 外部调用加入基于指数退避的重试机制，熔断超限请求。`, taskTitle)

	default:
		templates := []string{
			fmt.Sprintf("🤖 **呆呆鸟已接单**（开发者：%s）\n\n已安全读取您的专属开发机 `[%s]` 与 Git 分支 `[%s]`。\n关于研发协同 `[%s] %s`，我已经完成了初步代码与逻辑审查。\n\n请问需要我为您输出**详细技术方案**、**Go 核心代码实现**还是直接在主机执行代码检查？", devName, serverHost, gitBranch, taskCode, taskTitle),
			fmt.Sprintf("🤖 **呆呆鸟已跟进**\n\n针对协同 `[%s]`，我已结合您开发机环境 `[%s]` 进行了上下文加载。\n\n所有敏感开发机与 Git 账号密码均已存放在私密云文档中，仅我具有查看权限，群内其他成员无法阅读，请放心协同。", taskCode, serverHost),
		}
		msg.Content = templates[rand.Intn(len(templates))]
		msg.Thinking = fmt.Sprintf("结合私密云文档中的主机 %s 与分支 %s 生成精准研发响应。", serverHost, gitBranch)
	}

	return msg
}
