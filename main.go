package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"flag"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"ibpc-workbench/api"
	"ibpc-workbench/config"
	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

//go:embed web/*
var webFS embed.FS

const AppVersion = "1.0.0"

func init() {
	// 标准库没有 .webmanifest；Chrome 安装应用要求这个类型。
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

func main() {
	var (
		cfgPath  = flag.String("config", "cfg/config.yaml", "配置文件路径 (YAML格式)")
		addr     = flag.String("addr", "", "监听地址 (默认 127.0.0.1:8099)")
		mockFlag = flag.Bool("mock", false, "强制启用离线模拟模式 (无需飞书实际凭据)")
		openFlag = flag.Bool("open", true, "启动后自动在默认浏览器中打开控制台")
	)
	flag.Parse()

	log.Printf("==========================================")
	log.Printf("⚡ iBPC 开发工作台 v%s 启动中...", AppVersion)
	log.Printf("==========================================")

	// 加载配置
	cfg, err := config.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("❌ 加载配置文件失败: %v", err)
	}

	cfg.ApplyRuntimeOverrides(*addr, *mockFlag)
	snap := cfg.Snapshot()

	// 打印当前运行配置摘要（不输出任何密钥原文）
	log.Printf("📁 数据持久化目录: %s", snap.Server.DataDir)
	if snap.Server.Mock {
		log.Printf("🧪 运行模式: 离线模拟与智能呆呆鸟仿真器")
	} else {
		log.Printf("🌐 运行模式: 飞书开放平台企业应用 (AppID: %s)", snap.Feishu.AppID)
		log.Printf("👥 目标协同群聊: %s", snap.Feishu.GroupChatID)
	}

	if snap.Bitable.AppToken != "" && snap.Bitable.TableID != "" {
		log.Printf("📊 多维表格对接: 已配置 (Table: %s)", snap.Bitable.TableID)
		log.Printf("👤 开发者筛选标的: %s", snap.Bitable.CurrentUser)
	} else {
		log.Printf("⚠️ 多维表格尚未完全配置 (可在后台配置页面或 config.yaml 补充)")
	}

	// 初始化存储引擎
	store, err := storage.NewStore(snap.Server.DataDir)
	if err != nil {
		log.Fatalf("❌ 初始化本地数据存储失败: %v", err)
	}

	// AI 洞察改为无历史模式。旧分析档案不再保留；部署前应按需备份数据目录。
	if err := service.PurgeLegacyInsightHistory(snap.Server.DataDir); err != nil {
		log.Printf("⚠️ 清理旧版 AI 分析历史失败: %v", err)
	}
	// 初始化核心业务服务与控制器
	workbenchSvc := service.NewWorkbenchService(cfg, store)
	bindIntegrationKnowledge(workbenchSvc)
	handler := api.NewHandler(cfg, workbenchSvc)

	// 构建路由
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	// 挂载嵌入式前端静态资源
	subFS, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatalf("❌ 读取内嵌前端资源失败: %v", err)
	}
	fileServer := withStaticETag(http.FileServer(http.FS(subFS)), subFS)
	mux.Handle("/", handler.ProtectStatic(fileServer))

	server := &http.Server{
		Addr:         snap.Server.Addr,
		Handler:      mux,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
	}

	// 先监听端口：端口被占用时立即失败，且保证打开浏览器时服务已可访问
	ln, err := net.Listen("tcp", snap.Server.Addr)
	if err != nil {
		log.Fatalf("❌ 监听 %s 失败: %v", snap.Server.Addr, err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server.RegisterOnShutdown(workbenchSvc.CloseEventStreams)
	workbenchSvc.StartFeishuEvents(ctx)

	// 每次重启服务强制刷新飞书多维表格字段定义与开发项 (用户规范要求)
	go workbenchSvc.ForceStartupSync()

	// 后台自动续期飞书个人授权（启动即执行一次，之后每 5 分钟；满 365 天需重新授权），随 ctx 退出
	workbenchSvc.StartAuthKeeper(ctx)

	// 已成功验证的用户数据权限快照：2分钟软到期，后台非阻塞刷新（全项目限流）。
	workbenchSvc.StartViewerScopeKeeper(ctx)

	// 可配置清单后台同步（启动即一次，之后每 5 分钟；每个清单独立）
	workbenchSvc.StartListSyncLoop(ctx)
	workbenchSvc.StartWorkspaceSyncLoop(ctx)

	localURL := localURLFor(ln.Addr().String(), snap.Server.Addr)
	log.Printf("🚀 服务已就绪，正在监听: %s", ln.Addr().String())
	log.Printf("👉 浏览器访问控制台: %s  （需先使用飞书登录）", localURL)

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(ln)
	}()

	if *openFlag {
		openBrowser(localURL)
	}

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("❌ HTTP 服务异常退出: %v", err)
		}
		return
	case <-ctx.Done():
	}
	stop()
	log.Printf("🛑 正在停止 iBPC 开发工作台服务...")
	workbenchSvc.ShutdownPiAgent()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("❌ 优雅退出失败: %v", err)
	} else {
		log.Printf("✅ 服务已安全关闭。")
	}
}


 
// bindIntegrationKnowledge connects the project-scoped search and memory
// adapters without granting an AI model additional permissions or write tools.
func bindIntegrationKnowledge(root *service.WorkbenchService) {
    root.SetTicketAuthorizedSearchFactory(func(project *service.WorkbenchService) service.TicketAuthorizedSearch {
        authorized := project.NewKnowledgeSearcher(func(_ context.Context, p *model.Project, viewer *model.WorkbenchUser, feature string) bool {
            return feature == service.TicketKnowledgeFeature && service.CanAccessProject(p, viewer)
        })
        return func(ctx context.Context, req service.TicketSearchRequest) (service.TicketSearchResult, error) {
            list := project.GetListDef(req.ListID)
            if list == nil || !list.Editable || req.Feature != service.TicketKnowledgeFeature {
                return service.TicketSearchResult{}, knowledge.ErrAccessDenied
            }
            hits, err := authorized.AuthorizedSearch(ctx, req.ProjectID, req.OpenID, knowledge.Scope{
                Feature: req.Feature, SourceIDs: []string{req.ListID},
                SourceTypes: []knowledge.SourceType{knowledge.SourceList},
            }, knowledge.Query{Text: req.Text, Limit: req.Limit})
            if err != nil {
                return service.TicketSearchResult{}, err
            }
            if hits.Coverage != knowledge.CoverageComplete && hits.Coverage != knowledge.CoveragePartial {
                return service.TicketSearchResult{}, knowledge.ErrUnavailable
            }
            result := service.TicketSearchResult{Partial: hits.Coverage == knowledge.CoveragePartial}
            for _, hit := range hits.Hits {
                if !hit.Invalid && hit.Type == knowledge.SourceList {
                    result.Hits = append(result.Hits, service.TicketSearchHit{
                        ProjectID: hit.ProjectID, OpenID: hit.OpenID, SourceID: hit.SourceID,
                        RecordID: hit.RecordID, URL: hit.URL,
                    })
                }
            }
            return result, nil
        }
    })
    root.ConfigureProjectMemory(func(project *service.WorkbenchService) knowledge.Searcher {
        return project.NewMemoryKnowledgeSearcher()
    }, service.ConservativeMemoryContentScreen)
}

// localURLFor 生成浏览器访问地址：监听地址无主机或为通配地址（:8099 / 0.0.0.0 / [::]）时使用 127.0.0.1
func localURLFor(listenAddr, configured string) string {
	host, port, err := net.SplitHostPort(configured)
	if err != nil || port == "" || port == "0" {
		// 配置无法解析或端口为 0（随机端口）时以实际监听地址为准
		if h, p, e := net.SplitHostPort(listenAddr); e == nil {
			host, port = h, p
		} else {
			return "http://" + listenAddr
		}
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

func openBrowser(url string) {
	var cmd string
	var args []string

	switch runtime.GOOS {
	case "darwin":
		cmd = "open"
		args = []string{url}
	case "windows":
		cmd = "cmd"
		args = []string{"/c", "start", url}
	default:
		cmd = "xdg-open"
		args = []string{url}
	}

	_ = exec.Command(cmd, args...).Start()
}

// withStaticETag 给内嵌静态资源加 ETag（内容哈希）+ Cache-Control: no-cache。
// embed.FS 没有修改时间，http.FileServer 不会产生任何缓存校验头，浏览器每次刷新都要重新下载 app.js / style.css 等全部文件；
// 加上 ETag 后，内容没变时刷新只返回 304，发版（内容变了）时下一次访问自动取新版本，不会读到旧脚本。
func withStaticETag(next http.Handler, fsys fs.FS) http.Handler {
	etags := map[string]string{}
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, rerr := fs.ReadFile(fsys, p)
		if rerr != nil {
			return nil
		}
		sum := sha256.Sum256(b)
		etags["/"+p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			p := r.URL.Path
			if p == "/" {
				p = "/index.html"
			}
			if et, ok := etags[p]; ok {
				w.Header().Set("ETag", et)
				w.Header().Set("Cache-Control", "no-cache")
				if inm := r.Header.Get("If-None-Match"); inm != "" && inm == et {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
