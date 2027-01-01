package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	// _ "net/http/pprof"

	"github.com/fatih/color"
	"github.com/fsnotify/fsnotify"
	"github.com/hoshinonyaruko/gensokyo/Processor"
	"github.com/hoshinonyaruko/gensokyo/acnode"
	"github.com/hoshinonyaruko/gensokyo/adapter/qq"
	staterepo "github.com/hoshinonyaruko/gensokyo/adapter/state"
	"github.com/hoshinonyaruko/gensokyo/botstats"
	"github.com/hoshinonyaruko/gensokyo/buildinfo"
	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/dblocation"
	"github.com/hoshinonyaruko/gensokyo/echo"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/httpapi"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/imagehosting"
	"github.com/hoshinonyaruko/gensokyo/internal/application/media"
	"github.com/hoshinonyaruko/gensokyo/internal/application/outbound"
	configbootstrap "github.com/hoshinonyaruko/gensokyo/internal/infrastructure/config"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/hoshinonyaruko/gensokyo/server"
	"github.com/hoshinonyaruko/gensokyo/structs"
	"github.com/hoshinonyaruko/gensokyo/sys"
	"github.com/hoshinonyaruko/gensokyo/template"
	"github.com/hoshinonyaruko/gensokyo/url"
	"github.com/hoshinonyaruko/gensokyo/webui"
	"github.com/hoshinonyaruko/gensokyo/wsclient"
	"github.com/tencent-connect/botgo/sessions/multi"

	"github.com/gin-gonic/gin"
	"github.com/tencent-connect/botgo"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/event"
	"github.com/tencent-connect/botgo/openapi"
	openapiv2 "github.com/tencent-connect/botgo/openapi/v2"
	"github.com/tencent-connect/botgo/token"
	"github.com/tencent-connect/botgo/websocket"
)

// 消息处理器，持有 openapi 对象
var p *Processor.Processors

func main() {
	// 提升运行时默认崩溃输出：未捕获 panic 时打印所有 goroutine 堆栈
	mylog.InstallCrashHandler()
	// 主 goroutine 兜底：记录堆栈后重新抛出，保留运行时默认输出与非零退出码
	defer func() {
		if r := recover(); r != nil {
			mylog.RecordPanic("main", r)
			panic(r)
		}
	}()

	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "version", "-version", "--version":
			fmt.Println(buildinfo.Version())
			return
		case "run":
			args = args[1:]
		}
	}

	// 定义faststart命令行标志。默认为false。
	fastStart := flag.Bool("faststart", false, "start without initialization if set")
	tidy := flag.Bool("tidy", false, "backup and tidy your config.yml")
	cleanids := flag.Bool("clean_ids", false, "clean msg_id in ids bucket.")
	delids := flag.Bool("del_ids", false, "delete ids bucket, must backup idmap.db first!")
	delcache := flag.Bool("del_cache", false, "delete cache bucket, it is safe")
	compaction := flag.Bool("compaction", false, "compaction for apply db changes.")
	m := flag.Bool("m", false, "Maintenance mode")
	localLogger := flag.String("local-logger", "", "set to enable to write local log files")
	checkConfig := flag.Bool("check-config", false, "只校验配置并退出")
	configBackup := flag.Bool("config-backup", false, "备份当前配置文件并退出")
	configRestore := flag.String("config-restore", "", "从指定备份名恢复配置文件并退出")
	configDiff := flag.String("config-diff", "", "输出当前配置与指定文件的差异预览并退出")

	// 解析命令行参数到定义的标志。
	if err := flag.CommandLine.Parse(args); err != nil {
		log.Fatalf("error parsing flags: %v", err)
	}

	// 检查是否使用了-faststart参数
	if !*fastStart {
		sys.InitBase() // 如果不是faststart模式，则执行初始化
	}
	if *tidy {
		//备份配置 并刷新（先迁移再清理，见 tidyConfig）
		if err := tidyConfig(); err != nil {
			log.Fatalf("配置清理失败: %v", err)
		}
		log.Println("配置文件已更新为新版,当前配置文件已备份.如产生问题请到群196173384反馈开发者。")
		return
	}

	// 配置路径单一真源：本进程内所有配置读写（存在性检查/迁移/旧链加载/热重载/新链 bootstrap）
	// 共用此路径，并注入 webui，保证「网页保存的 = 主进程读的」——旧实现保存到 exe 目录而
	// 主进程按 CWD 相对路径读取，两者目录不同时保存的配置会丢失。
	configPath := "config.yml"
	config.SetConfigPath(configPath)
	webui.SetConfigPath(configPath)

	// -check-config：只读校验配置并退出（不迁移、不写盘、不创建模板）
	if *checkConfig {
		os.Exit(runConfigCheck(configPath, os.Stdout))
	}
	// 配置备份 / 恢复 / 差异预览（CLI 入口，生产消费 configbootstrap 的备份与差分实现）
	if *configBackup {
		os.Exit(runConfigBackup(configPath, os.Stdout))
	}
	if *configRestore != "" {
		os.Exit(runConfigRestore(configPath, *configRestore, os.Stdout))
	}
	if *configDiff != "" {
		os.Exit(runConfigDiff(configPath, *configDiff, os.Stdout))
	}

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		var ip string
		var err error
		// 检查操作系统是否为Android
		if runtime.GOOS == "android" {
			ip = "127.0.0.1"
		} else {
			// 获取内网IP地址
			ip, err = sys.GetLocalIP()
			if err != nil {
				log.Println("Error retrieving the local IP address:", err)
				ip = "127.0.0.1"
			}
		}
		// 将 <YOUR_SERVER_DIR> 替换成实际的内网IP地址 确保初始状态webui能够被访问
		configData := strings.Replace(template.ConfigTemplate, "<YOUR_SERVER_DIR>", ip, -1)

		// 将修改后的配置写入 config.yml
		err = os.WriteFile(configPath, []byte(configData), 0644)
		if err != nil {
			log.Println("Error writing config.yml:", err)
			return
		}

		log.Println("请配置config.yml然后再次运行.")
		log.Print("按下 Enter 继续...")
		bufio.NewReader(os.Stdin).ReadBytes('\n')
		os.Exit(0)
	}

	// 主逻辑
	// 配置 v2 自动迁移：版本低于 2 时原地升级（原文件备份为 config.yml.v1.bak），任一步失败立即退出。
	if err := configbootstrap.MigrateFile(configPath); err != nil {
		log.Fatalf("配置迁移失败: %v", err)
	}

	// 加载配置
	conf, err := config.LoadConfig(configPath, false)
	if err != nil {
		log.Fatalf("error: %v", err)
	}

	// 配置热重载；shutdown 时经 stopConfigWatcher 停止 watcher 协程
	stopConfigWatcher := setupConfigWatcher(configPath)

	// 统一优雅关闭入口：SIGINT/SIGTERM、WebUI 管理操作、内部致命错误都向 shutdownCh 投递 reason。
	// 通道容量 1 + 非阻塞投递：只有首个 reason 生效，重复触发（如 WebUI 连点）不阻塞调用方。
	shutdownCh, requestShutdown := newShutdownTrigger()
	webui.SetShutdownFunc(requestShutdown)

	// 信号提前注册：后续启动步骤（QQ 登录、反向 WS 拨号）阻塞期间 Ctrl+C/SIGTERM
	// 仍能走统一优雅关闭，而不是被运行时默认处理直接终止进程。
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	sys.SetTitle(conf.Settings.Title)
	webuiURL := config.ComposeWebUIURL(conf.Settings.Lotus)     // 调用函数获取URL
	webuiURLv2 := config.ComposeWebUIURLv2(conf.Settings.Lotus) // 调用函数获取URL

	var api openapi.OpenAPI
	var apiV2 openapi.OpenAPI
	var wsClients []*wsclient.WebSocketClient
	var nologin bool
	var meFetchErr error     // 保存获取机器人详情失败的原始错误,供登录失败红字提示复用
	var botstatsDBReady bool // botstats.CloseDB 不判空：仅在 InitializeDB 成功后调用，避免首跑/登录失败时关闭 panic

	//logger
	logLevel := mylog.GetLogLevelFromConfig(config.GetLogLevel())
	localFileLogger := config.GetSaveLogs() || strings.EqualFold(strings.TrimSpace(*localLogger), "enable")
	loggerAdapter := mylog.NewMyLogAdapter(logLevel, localFileLogger)
	mylog.SetLogLevel(logLevel)
	botgo.SetLogger(loggerAdapter)

	// 自定义数据库位置:配置加载后、任何数据库打开前,完成 idmap 族路径解析/可达性探测/迁移裁决
	dblocation.Setup()

	if *m {
		// 维护模式
		conf.Settings.WsAddress = []string{"ws://127.0.0.1:50000"}
		conf.Settings.EnableWsServer = false
	}

	// 创建webui数据库
	webui.InitializeDB()
	defer webui.CloseDB()
	// 创建消息台会话历史数据库
	webui.InitializeMessageHistoryDB()
	defer webui.CloseMessageHistoryDB()

	// 首屏 GUI 保障：webui/HTTP 服务、采样器、auto_open 与横幅先于 token/QQ 连接与
	// 反向 WS dial 启动——首跑（无连接器/坏 token）用户先看到控制台地址而非重试/报错日志。
	// 注入 WebUI 会话 provider：读取统一会话管理器 wsclient.Default——反向 WS 在 dial 完成后注册，
	// 正向 WS 随连接动态注册/注销；获取机器人详情失败时无会话注册，列表自然为空。
	webui.SetSessionProvider(&webuiSessionProvider{})

	//图片上传 调用次数限制
	rateLimiter := server.NewRateLimiter()
	// 根据 lotus 的值选择端口
	var serverPort string
	if !conf.Settings.Lotus {
		serverPort = conf.Settings.Port
	} else {
		serverPort = conf.Settings.BackupPort
	}
	r := newGinEngine(config.GetDeveloperLog())
	hr := newGinEngine(config.GetDeveloperLog())
	// 未启用 gRPC（Lotus 模式）时注册 HTTP IDMap 查询路由；启用时由 initLotusGrpc 接管（调用已移至机器人协程启动之后）
	if !conf.Settings.LotusGrpc {
		r.GET("/getid", server.IDMapAuthMiddleware(), server.GetIDHandler)
	}

	// Webhook 处理器（有界队列容量 5000）；worker 随构造启动，路由侧就绪守卫（webhookRouteHandler）
	// 在 processor 发布之前回 503 让平台重试，避免启动窗口事件被提前 ACK 后丢弃。
	webhookHandler := server.NewWebhookHandler(5000)
	// 暴露给 /metrics 输出队列/丢弃/死信统计
	metricsWebhookHandler = webhookHandler

	uploadAuth := server.UploadAuthMiddleware()

	r.GET("/updateport", uploadAuth, server.HandleIpupdate)
	r.POST("/delpic", uploadAuth, server.DeleteImageHandler(rateLimiter))
	// 探针端点不挂 uploadAuth：/healthz 只反映进程存活，/readyz 反映依赖是否就绪
	r.GET("/healthz", HealthzHandler)
	r.GET("/readyz", ReadyzHandler)
	r.GET("/metrics", uploadAuth, MetricsHandler)
	r.POST("/uploadpic", uploadAuth, server.UploadBase64ImageHandler(rateLimiter))
	r.POST("/uploadpicv2", uploadAuth, server.UploadBase64ImageHandlerV2(rateLimiter, appRuntime.ApiV2))
	r.POST("/uploadrecord", uploadAuth, server.UploadBase64RecordHandler(rateLimiter))
	// 使用 CreateHandleValidation，传入 WebhookHandler 实例
	server.InitPrivateKey(conf.Settings.ClientSecret)
	//r.POST("/"+conf.Settings.WebhookPath, server.CreateHandleValidationSafe(webhookHandler))

	// webhook 处理链：UnionFanout 转发 → 验签/入队；外层就绪守卫在 processor 未就绪时回 503 让平台重试
	webhookChain := UnionFanout(server.CreateHandleValidationSafe(webhookHandler))
	r.POST("/"+conf.Settings.WebhookPath, webhookRouteHandler(webhookChain))

	r.Static("/channel_temp", "./channel_temp")
	if config.GetFrpPort() == "0" && !config.GetDisableWebui() {
		//webui和它的api
		webuiGroup := r.Group("/webui")
		{
			webuiGroup.GET("/*filepath", webui.CombinedMiddleware(appRuntime.ApiV2))
			webuiGroup.POST("/*filepath", webui.CombinedMiddleware(appRuntime.ApiV2))
			webuiGroup.PUT("/*filepath", webui.CombinedMiddleware(appRuntime.ApiV2))
			webuiGroup.DELETE("/*filepath", webui.CombinedMiddleware(appRuntime.ApiV2))
			webuiGroup.PATCH("/*filepath", webui.CombinedMiddleware(appRuntime.ApiV2))
		}
	} else {
		mylog.Println("Either FRP port is set to '0' or WebUI is disabled.")
	}
	//正向http api
	http_api_address := config.GetHttpAddress()
	if http_api_address != "" {
		mylog.Println("正向http api启动成功,监听" + http_api_address + "若有需要,请对外放通端口...")
		hr.GET("/metrics", MetricsHandler)
		hr.NoRoute(httpapi.CombinedMiddleware(appRuntime.Api, appRuntime.ApiV2))
	}
	//正向ws
	if conf.Settings.AppID != 12345 {
		if conf.Settings.EnableWsServer {
			wspath := config.GetWsServerPath()
			// 动态 wrapper：按请求读 runtimeState 中的 processor 与 apiv1/apiv2 快照；
			// processor 未就绪时回 503，避免 WsHandlerWithDependencies 对 nil processor panic。
			wsRoute := forwardWSRouteHandler()
			if wspath == "nil" {
				r.GET("", wsRoute)
				mylog.Println("正向ws启动成功,监听0.0.0.0:" + serverPort + "请注意设置ws_server_token(可空),并对外放通端口...")
			} else {
				r.GET("/"+wspath, wsRoute)
				mylog.Println("正向ws启动成功,监听0.0.0.0:" + serverPort + "/" + wspath + "请注意设置ws_server_token(可空),并对外放通端口...")
			}
		}
	}
	r.POST("/url", url.CreateShortURLHandler)
	r.GET("/url/:shortURL", url.RedirectFromShortURLHandler)
	if config.GetIdentifyFile() {
		appIDStr := config.GetAppIDStr()
		fileName := appIDStr + ".json"
		r.GET("/"+fileName, func(c *gin.Context) {
			content := fmt.Sprintf(`{"bot_appid":%d}`, config.GetAppID())
			c.Header("Content-Type", "application/json")
			c.String(200, content)
		})

		// 调用 config.GetIdentifyAppids 获取 appid 数组
		identifyAppids := config.GetIdentifyAppids()

		// 如果 identifyAppids 不是 nil 且有多个元素
		if len(identifyAppids) >= 1 {
			// 从数组中去除 config.GetAppID() 来避免重复
			var filteredAppids []int64
			for _, appid := range identifyAppids {
				if appid != int64(config.GetAppID()) {
					filteredAppids = append(filteredAppids, appid)
				}
			}

			// 为每个 appid 设置路由
			for _, appid := range filteredAppids {
				fileName := fmt.Sprintf("%d.json", appid)
				r.GET("/"+fileName, func(c *gin.Context) {
					content := fmt.Sprintf(`{"bot_appid":%d}`, appid)
					c.Header("Content-Type", "application/json")
					c.String(200, content)
				})
			}
		}
	}
	// 创建一个http.Server实例（主服务器）
	httpServer := server.NewHTTPServer("0.0.0.0:"+serverPort, r)
	mylog.Printf("gin运行在%v端口", serverPort)
	// 收集全部 HTTP server 指针，关闭时统一 Shutdown
	httpServers := []*http.Server{httpServer}

	useSSL := serverPort == "443" || conf.Settings.ForceSSL
	var httpServerHttpPortAfterSSL *http.Server
	if useSSL {
		// SSL 回落端口：主服务器使用 443 或 ForceSSL 时同时提供 HTTP 服务
		httpServerHttpPortAfterSSL = server.NewHTTPServer("0.0.0.0:"+conf.Settings.HttpPortAfterSSL, r)
		httpServers = append(httpServers, httpServerHttpPortAfterSSL)
	}

	// 同步绑定监听端口：失败立即退出（fail-fast，恢复旧语义），不再继续 QQ 登录/打开数据库；
	// 绑定成功后在后台 Serve，运行期意外退出才走 requestShutdown 优雅关闭。
	mainLn, err := listenTCP("0.0.0.0:" + serverPort)
	if err != nil {
		log.Fatalf("listen: %s\n", err)
	}
	go func() {
		if useSSL {
			// 使用HTTPS
			crtPath := config.GetCrtPath()
			keyPath := config.GetKeyPath()
			if crtPath == "" || keyPath == "" {
				log.Printf("crt or key path is missing for HTTPS")
				_ = mainLn.Close()
				requestShutdown("http_listen_error: crt or key path is missing for HTTPS")
				return
			}
			if err := httpServer.ServeTLS(mainLn, crtPath, keyPath); err != nil && err != http.ErrServerClosed {
				log.Printf("listen (HTTPS): %s\n", err)
				requestShutdown("http_listen_error: " + err.Error())
			}
		} else {
			// 使用HTTP
			if err := httpServer.Serve(mainLn); err != nil && err != http.ErrServerClosed {
				log.Printf("listen: %s\n", err)
				requestShutdown("http_listen_error: " + err.Error())
			}
		}
	}()

	// 如果主服务器使用443端口或conf.Settings.ForceSSL为true，同时在一个新的goroutine中启动conf.Settings.HttpPortAfterSSL端口的HTTP服务器
	if useSSL {
		sslLn, err := listenTCP("0.0.0.0:" + conf.Settings.HttpPortAfterSSL)
		if err != nil {
			log.Fatalf("listen (HTTP %s): %s\n", conf.Settings.HttpPortAfterSSL, err)
		}
		go func() {
			if err := httpServerHttpPortAfterSSL.Serve(sslLn); err != nil && err != http.ErrServerClosed {
				log.Printf("listen (HTTP %s): %s\n", conf.Settings.HttpPortAfterSSL, err)
				requestShutdown("http_listen_error: " + err.Error())
			}
		}()
	}
	// 创建 httpapi 的http server
	var httpServerHttpApi *http.Server
	if http_api_address != "" {
		httpServerHttpApi = server.NewHTTPServer(http_api_address, hr)
		httpServers = append(httpServers, httpServerHttpApi)
		apiLn, err := listenTCP(http_api_address)
		if err != nil {
			log.Fatalf("http api listen: %s\n", err)
		}
		go func() {
			if err := httpServerHttpApi.Serve(apiLn); err != nil && err != http.ErrServerClosed {
				mylog.Printf("http apilisten: %s\n", err)
			}
		}()
	}

	// 监控后台采样器：启动立即首采 + 每 5 秒一采，环形缓冲 60 条（§4.5）；精简构建为空实现。
	webui.StartMonitorSampler()

	// auto_open_webui：与 webui 路由注册同门控——webui 被禁用时不开；仅在启动时判定一次，
	// 修改配置后需重启。goroutine 内先就绪轮询再执行平台命令，失败仅记警告，不阻塞后续反向 WS dial。
	if config.GetAutoOpenWebui() {
		if config.GetFrpPort() == "0" && !config.GetDisableWebui() {
			mylog.Printf("webui: auto_open_webui 已开启，将自动打开浏览器: %s", webuiURL)
			go maybeOpenWebUI(webuiURL)
		} else {
			var reasons []string
			if config.GetFrpPort() != "0" {
				reasons = append(reasons, fmt.Sprintf("frp_port=%s（仅 frp_port=0 时启用 webui）", config.GetFrpPort()))
			}
			if config.GetDisableWebui() {
				reasons = append(reasons, "disable_webui=true")
			}
			mylog.Printf("webui: auto_open_webui 已开启但不会自动打开浏览器: %s", strings.Join(reasons, "; "))
		}
	}

	// 使用color库输出天蓝色的文本；先于 token/QQ 连接与反向 WS dial 打印且仅一次——
	// 首跑（无连接器/坏 token）用户先看到控制台地址而非重试/报错日志。
	cyan := color.New(color.FgCyan)
	cyan.Printf("Gensokyo-NewQQ - Te-River\n")
	cyan.Printf("欢迎来到Gensokyo-NewQQ, 控制台地址: %s\n", webuiURL)
	cyan.Printf("%s\n", template.Logo)
	cyan.Printf("欢迎来到Gensokyo-NewQQ, 公网控制台地址(需开放端口): %s\n", webuiURLv2)

	if conf.Settings.AppID == 12345 {
		// 首跑：横幅已在服务启动处打印（控制台地址可见），此处仅提示完成配置后重启。
		log.Println("请完成机器人配置后重启框架。")
	} else {
		//获取bot的token
		token := token.BotToken(conf.Settings.AppID, conf.Settings.ClientSecret, conf.Settings.Token, token.TypeQQBot)

		ctx := context.Background()
		// 获取 AccessToken 失败不再退出进程：WebUI/HTTP 继续可用，/readyz 报告 qq_init_failed
		initOK := true
		if err := token.InitToken(ctx); err != nil {
			log.Printf("获取 QQ AccessToken 失败（继续提供 WebUI/HTTP 服务，/readyz 报告未就绪）: %v", err)
			appRuntime.SetQQInitError("token_init: " + err.Error())
			initOK = false
		}
		if initOK {

			//读取intent
			if len(conf.Settings.TextIntent) == 0 {
				// 如果 TextIntent 数组为空，抛出错误
				panic(errors.New("TextIntent is empty, at least one intent should be specified"))
			}

			//创建api
			if !conf.Settings.SandBoxMode {
				// 创建 v1 版本的 OpenAPI 实例
				if err := botgo.SelectOpenAPIVersion(openapi.APIv1); err != nil {
					log.Fatalln(err)
				}
				api = botgo.NewOpenAPI(token).WithTimeout(120 * time.Second)
				log.Println("创建 apiv1 成功")

				// 创建 v2 版本的 OpenAPI 实例
				if err := botgo.SelectOpenAPIVersion(openapi.APIv2); err != nil {
					log.Fatalln(err)
				}
				apiV2 = botgo.NewOpenAPI(token).WithTimeout(120 * time.Second)
				log.Println("创建 apiv2 成功")
				// 输出当前 API 域名,便于用户确认新旧构建(旧版固定Token构建使用旧域名)
				log.Printf("API 域名: %s", openapiv2.PublicAPIEndpoint)
			} else {
				// D1 后官方已统一域名,sandbox_mode 不再指向独立沙箱域名,提示用户请求仍发往正式域名
				log.Println("Warning: sandbox_mode=true,官方已统一域名,沙箱请求现指向 api.bot.qq.com(与正式环境相同)")
				// 创建 v1 版本的 OpenAPI 实例
				if err := botgo.SelectOpenAPIVersion(openapi.APIv1); err != nil {
					log.Fatalln(err)
				}
				api = botgo.NewSandboxOpenAPI(token).WithTimeout(120 * time.Second)
				log.Println("创建 沙箱 apiv1 成功")

				// 创建 v2 版本的 OpenAPI 实例
				if err := botgo.SelectOpenAPIVersion(openapi.APIv2); err != nil {
					log.Fatalln(err)
				}
				apiV2 = botgo.NewSandboxOpenAPI(token).WithTimeout(120 * time.Second)
				log.Println("创建 沙箱 apiv2 成功")
			}

			// 发布 apiv1/apiv2 到 runtimeState：webui/httpapi/正向 WS/上传的引擎注册先于
			// 创建发生（首屏 GUI 保障），各端点按请求读快照；未发布期间按各自既有语义处理。
			appRuntime.SetApi(api, apiV2)

			// QQ官方图床（oss_type=7）provider 接线：复用 handlers 的素材管理链（qqbot-media://），
			// 按请求读 appRuntime.ApiV2() 快照，避免 imagehosting 反向依赖 handlers。
			imagehosting.SetQQOfficialUploader(func(data []byte, filename string) (string, error) {
				return handlers.UploadQQOfficialImage(appRuntime.ApiV2(), data, filename)
			})

			// state 衔接处：注入 echo 仓储实现（与 config bootstrap 无关，始终可用）。
			handlers.SetStateRepositories(staterepo.NewEchoSequenceRepository(), staterepo.NewEchoContextRepository())

			// 分层架构装配：加载 config 快照并注入出站/媒体服务（消息链路一律走新链）。
			// 失败时立即退出：不再存在 legacy 回退语义。
			mgr, berr := configbootstrap.Bootstrap(configPath)
			if berr != nil {
				log.Fatalf("分层架构 config bootstrap 失败: %v", berr)
			}
			snap := mgr.Snapshot()
			handlers.SetOutboundService(outbound.NewServiceWithConfig(
				qq.NewQQSender(api, apiV2, qq.LegacySenderFuncs{Group: handlers.SendFoundItemsGroup, Private: handlers.SendFoundItemsPrivate, Parts: handlers.PartsToFoundItems}),
				outbound.DefaultRetryPolicy(qq.NewClassifier()),
				configbootstrap.OutboundConfigFrom(snap),
			))
			handlers.SetMediaService(media.NewService(nil), configbootstrap.MediaPolicyFrom(snap))

			configURL := config.GetDevelop_Acdir()
			fix11300 := config.GetFix11300()
			var me *dto.User
			if configURL == "" && !fix11300 { // 执行API请求 显示机器人信息
				me, err = api.Me(ctx) // Adjusted to pass only the context
				if err != nil {
					meFetchErr = err
					appRuntime.SetQQInitError("login: " + err.Error())
					log.Printf("Error fetching bot details: %v\n", err)
					// 按官方错误码输出针对性排障指引(11245=固定Token已禁用,11243=Token错误)
					log.Println(botDetailsErrorHint(err))
					//return
					nologin = true
				}
				log.Printf("Bot details: %+v\n", me)
			} else {
				log.Printf("自定义ac地址模式...请从日志手动获取bot的真实id并设置,不然at会不正常")
			}

			if !nologin {
				// 进程内 processor 单例：仅在此处创建一次；dialReverseWs 只更新反向 WS 客户端列表，不重建实例。
				// 发布（appRuntime.Set）延后到 idmap/botstats/BotID/intent handler 全部就绪之后，
				// 发布前 webhook/正向 WS 路由守卫回 503，避免启动窗口事件被提前 ACK 后丢弃。
				p = Processor.NewProcessorV2(api, apiV2, &conf.Settings)
				Processor.SetInbound(p)

				//创建idmap服务器 数据库
				idmap.InitializeDB()
				//创建botstats数据库
				botstats.InitializeDB()
				botstatsDBReady = true

				//关闭时候释放数据库
				defer idmap.CloseDB()
				defer botstats.CloseDB()

				if *delids {
					mylog.Printf("开始删除ids\n")
					idmap.DeleteBucket("ids")
					mylog.Printf("ids删除完成\n")
					return
				}
				if *delcache {
					mylog.Printf("开始删除cache\n")
					idmap.DeleteBucket("cache")
					mylog.Printf("cache删除完成\n")
					return
				}
				if *cleanids {
					mylog.Printf("开始清理ids中的msg_id\n")
					idmap.CleanBucket("ids")
					mylog.Printf("ids清理完成\n")
					return
				}
				if *compaction {
					mylog.Printf("开始整理idmap.db\n")
					idmap.CompactionIdmap()
					mylog.Printf("idmap.db整理完成\n")
					return
				}

				if configURL == "" && !fix11300 { //初始化handlers
					handlers.BotID = me.ID
				} else { //初始化handlers
					handlers.BotID = config.GetDevBotid()
				}

				handlers.AppID = fmt.Sprintf("%d", conf.Settings.AppID)

				startGateway := shouldStartQQGateway(&conf.Settings)
				var wsInfo *dto.WebsocketAP
				if startGateway {
					info, err := apiV2.WS(ctx, nil, "")
					if err != nil {
						log.Printf("获取 QQ WebSocket 连接信息失败（继续提供 WebUI/HTTP 服务，/readyz 报告未就绪）: %v", err)
						appRuntime.SetQQInitError("ws_info: " + err.Error())
					}
					wsInfo = info
				} else {
					log.Println("disable_ws=true：跳过官方 QQ Gateway WebSocket，继续注册事件处理器与 Webhook")
				}

				if !startGateway || wsInfo != nil {
					if wsInfo != nil {
						fmt.Printf("分片建议\n")
						fmt.Printf("建议的分片数量:%d\n", wsInfo.Shards)
						fmt.Printf("每 24 小时可创建 Session 数:%d\n", wsInfo.SessionStartLimit.Total)
						fmt.Printf("目前还可以创建的 Session 数:%d\n", wsInfo.SessionStartLimit.Remaining)
						fmt.Printf("重置计数的剩余时间(ms):%d\n", wsInfo.SessionStartLimit.ResetAfter)
						fmt.Printf("每 5s 可以创建的 Session 数:%d\n", wsInfo.SessionStartLimit.MaxConcurrency)
					}

					// Webhook 模式也需要按 text_intent 注册事件处理器。
					intent, enabledHandlers := registerTextIntentHandlers(conf.Settings.TextIntent)

					// 发现未知事件模式：订阅所有未使用的 intent 位
					if config.GetDiscoverUnknownEvents() {
						unknownBits := []int{6, 7, 8, 11, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 31}
						for _, bit := range unknownBits {
							intent |= dto.Intent(1 << bit)
						}
						log.Printf("发现未知事件模式已启用，额外订阅的 intent 位: %v", unknownBits)
					}

					// 自动订阅：开启 global_group_msg_rre_to_message 时自动注册两个群推送开关事件；
					// 旧事件官方已宣布下线（停推切换日未公布），后继 GROUP_BOT_RECV_SCOPE_CHANGE 一并自动订阅，
					// 旧两事件保留为兼容回退，收到时会打观测日志
					if config.GetGlobalGroupMsgRejectReciveEventToMessage() {
						for _, name := range []string{"GroupMsgRejectHandler", "GroupMsgReceiveHandler", "GroupBotRecvScopeChangeHandler"} {
							if handler, ok := getHandlerByName(name); ok {
								enabledHandlers[name] = true
								intent |= websocket.RegisterHandlers(handler)
								log.Printf("自动订阅 intent: %s（global_group_msg_rre_to_message 开启）", name)
							}
						}
					}
					intent = applyDisallowedIntentPolicy(intent, enabledHandlers)
					log.Printf("注册 intents: %v\n", intent)

					// 同步旧库计数器到新库（阻塞），避免接收事件时分配冲突的虚拟 ID。
					idmap.StartMigration()

					// handler 和 ID 映射就绪后发布 processor，避免启动期间的 Webhook 事件被提前 ACK。
					appRuntime.Set(nil, p)
					go webhookHandler.ListenAndProcessMessages()

					if wsInfo != nil {
						// 启动session manager以管理websocket连接
						// 指定需要启动的分片数为 2 的话可以手动修改 wsInfo
						if conf.Settings.ShardCount == 1 {
							go func() {
								wsInfo.Shards = uint32(conf.Settings.ShardNum)
								if wsInfo.Shards == 1 {
									if err := botgo.NewSessionManager().Start(wsInfo, token, &intent); err != nil {
										log.Fatalln(err)
									}
								} else {
									multi.NewShardManager(wsInfo, token, &intent).StartAllShards()
								}
							}()
							log.Printf("不使用分片,所有信息都由当前gensokyo处理...\n")
						} else {
							go func() {
								wsInfoSingle := &dto.WebsocketAPSingle{
									URL:               wsInfo.URL,
									ShardCount:        uint32(conf.Settings.ShardCount),
									ShardID:           uint32(conf.Settings.ShardID),
									SessionStartLimit: wsInfo.SessionStartLimit,
								}
								if err := botgo.NewSessionManager().StartSingle(wsInfoSingle, token, &intent); err != nil {
									log.Fatalln(err)
								}
							}()
							log.Printf("使用%d个分片,当前是第%d个分片,比如：[0,4]，代表分为四个片，当前链接是第 0 个片,业务稍后应该继续多开gensokyo,可在不同的服务器和ip地址 shard 为[1,4],[2,4],[3,4]的链接，才能完整接收和处理事件。\n", conf.Settings.ShardCount, conf.Settings.ShardID)
						}
					}
				}

			} else {
				// 设置颜色为红色
				red := color.New(color.FgRed)
				// 输出红色文本:按错误类型给出对应指引,不再笼统让用户"设置正确的token"
				red.Println(botDetailsErrorHint(meFetchErr))
			}
		} // end if initOK
	}

	// 使用 gRPC（Lotus 模式）或 HTTP 处理 IDMap：置于机器人协程（session manager）启动之后；
	// gRPC Serve 在后台 goroutine 运行，关闭时经返回的 stop 函数停止
	stopLotusGrpc := initLotusGrpc(conf.Settings.Lotus, conf.Settings.LotusGrpc, conf.Settings.LotusGrpcPort)

	// dialReverseWs 启动反向 WS dial 块（原启动序列抽出，架构契约 §5）：webui/HTTP 服务
	// 就绪后再执行，dial 重试不再阻塞 webui；守卫与原位置同语义——仅 AppID 已配置且
	// 机器人详情获取成功时执行。完成时把最终 wsClients/processor 写入 appRuntime，会话页渐现。
	dialReverseWs := func() {
		if !allEmpty(conf.Settings.WsAddress) {
			wsClientChan := make(chan *wsclient.WebSocketClient, len(conf.Settings.WsAddress))
			errorChan := make(chan error, len(conf.Settings.WsAddress))
			// 定义计数器跟踪尝试建立的连接数
			attemptedConnections := 0
			for _, wsAddr := range conf.Settings.WsAddress {
				if wsAddr == "" {
					continue // Skip empty addresses
				}
				attemptedConnections++ // 增加尝试连接的计数
				go func(address string) {
					retry := config.GetLaunchReconectTimes()
					var BotID uint64
					if config.GetUseUin() {
						BotID = uint64(config.GetUinint64())
					} else {
						BotID = conf.Settings.AppID
					}
					wsClient, err := wsclient.NewWebSocketClient(address, BotID, api, apiV2, retry)
					if err != nil {
						log.Printf("Error creating WebSocketClient for address(连接到反向ws失败) %s: %v\n", address, err)
						errorChan <- err
						return
					}
					wsClientChan <- wsClient
				}(wsAddr)
			}
			// 获取连接成功后的wsClient
			for i := 0; i < attemptedConnections; i++ {
				select {
				case wsClient := <-wsClientChan:
					wsClients = append(wsClients, wsClient)
				case err := <-errorChan:
					log.Printf("Error encountered while initializing WebSocketClient: %v\n", err)
				}
			}

			// 预热 action Registry（可选；未预热时惰性构建，行为一致）。
			for _, wc := range wsClients {
				callapi.PrewarmRegistry(wc, api, apiV2)
			}

			// 不重建 processor：反向 WS 客户端列表在 dial 完成后写入单例
			if len(wsClients) == 0 {
				log.Println("Error: Not all wsClients are initialized!(反向ws未设置或全部连接失败)")
			} else {
				log.Println("All wsClients are successfully initialized.")
			}
		} else {
			// 未配置反向 WS：仅提示拓扑并设置 HttpOnlyBot；processor 已在 !nologin 分支创建一次，不在此重建
			// 如果只启动了http api
			if !conf.Settings.EnableWsServer {
				if conf.Settings.HttpAddress != "" {
					// 对全局生效
					conf.Settings.HttpOnlyBot = true
					log.Println("提示,目前只启动了httpapi,正反向ws均未配置.")
				} else {
					log.Println("提示,目前你配置了个寂寞,httpapi没设置,正反ws都没配置.")
				}
			} else {
				if conf.Settings.HttpAddress != "" {
					log.Println("提示,目前启动了正向ws和httpapi,未连接反向ws")
				} else {
					log.Println("提示,目前启动了正向ws,未连接反向ws,httpapi未开启")
				}
			}
		}
		if p != nil {
			p.SetReverseClients(wsClients)
		}
		appRuntime.Set(wsClients, p)
	}

	//杂七杂八的地方
	if conf.Settings.MemoryMsgid {
		echo.StartCleanupRoutine()
	}
	idmap.StartUsernameCacheCleanup()

	// 启动序列完成：HTTP 服务已起、processor/API 已发布、信号处理已注册，/readyz 转为就绪。
	// 反向 WS dial 异步执行（go dialReverseWs）：拨号重试不再阻塞关闭信号处理，也不再让
	// /readyz 长时间停在未就绪；完成后会话页经 appRuntime 快照渐现。
	appRuntime.MarkReady()
	if conf.Settings.AppID != 12345 && meFetchErr == nil && appRuntime.QQInitError() == "" && appRuntime.Processor() != nil {
		go dialReverseWs()
	}

	// 阻塞主线程，直到收到终止信号或内部/WebUI 关闭请求
	var reason string
	select {
	case sig := <-sigCh:
		reason = "signal:" + sig.String()
	case reason = <-shutdownCh:
	}

	// 关闭序列期间再次收到终止信号则强制退出，避免卡在排空/关闭步骤
	go func() {
		sig := <-sigCh
		log.Printf("收到第二次终止信号(%s)，强制退出", sig)
		os.Exit(1)
	}()

	// 优雅关闭序列：幂等（sync.Once）、总超时 45s（覆盖 webhook 排空 5s + 会话关闭 + HTTP 10s 等串行预算）；任何一步失败仅记日志，不中断后续步骤
	var shutdownOnce sync.Once
	shutdown := func(r string) {
		shutdownOnce.Do(func() {
			start := time.Now()
			mylog.Printf("开始优雅关闭: %s", r)
			watchdog := time.AfterFunc(45*time.Second, func() {
				log.Println("优雅关闭超过 45s，强制退出")
				os.Exit(1)
			})
			defer watchdog.Stop()

			step := func(name string, fn func()) {
				defer func() {
					if rec := recover(); rec != nil {
						mylog.Printf("关闭步骤 %s panic: %v", name, rec)
					}
				}()
				mylog.Printf("关闭步骤: %s", name)
				fn()
			}

			// 1. /readyz 立即转为 503 shutting_down
			appRuntime.MarkShuttingDown()

			// 2. 停止配置热重载
			step("config_watcher", func() { stopConfigWatcher() })

			// 3. 停止内存清理协程；idmap 用户名缓存清理协程没有 Stop 接口（idmap 包只提供 StartUsernameCacheCleanup），随进程退出结束
			step("echo_cleanup", func() {
				if conf.Settings.MemoryMsgid {
					echo.StopCleanupRoutine()
				}
			})

			// 4. webhook 队列排空（幂等，最长 5s）
			step("webhook_drain", func() { webhookHandler.Close() })

			// 5. 关闭全部 WS 会话（统一管理器含正反向，幂等），再对 processor 的正向客户端兜底
			step("ws_close_all", func() { wsclient.Default.CloseAll() })
			step("ws_server_clients", func() {
				if proc := appRuntime.Processor(); proc != nil {
					for _, wsClient := range proc.WsServerClientsSnapshot() {
						if err := wsClient.Close(); err != nil {
							log.Printf("Error closing WebSocket server client: %v\n", err)
						}
					}
				}
			})

			// 6. 逐个关闭 HTTP server（共享 10s context）
			step("http_shutdown", func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				for _, srv := range httpServers {
					if err := srv.Shutdown(ctx); err != nil {
						log.Printf("Error shutting down HTTP server %s: %v", srv.Addr, err)
					}
				}
			})

			// 7. 停止 gRPC server
			step("grpc_stop", func() {
				if stopLotusGrpc != nil {
					stopLotusGrpc()
				}
			})

			// 8. 关闭数据库（defer 中的关闭作为兜底，bbolt Close 幂等）
			step("db_close", func() {
				url.CloseDB()
				idmap.CloseDB()
				if botstatsDBReady {
					botstats.CloseDB()
				}
				webui.CloseMessageHistoryDB()
				webui.CloseDB()
			})

			mylog.Printf("优雅关闭完成，耗时 %v", time.Since(start))
		})
	}
	shutdown(reason)
}

// runtimeState 守护 apiv1/apiv2、反向 WS 客户端与 processor 的跨 goroutine 读写（架构契约 §5）：
// Set 写锁、读快照读锁。启动期先入早期 processor，dial 完成时以最终状态覆盖；
// apiv1/apiv2 于创建成功后经 SetApi 发布——webui/httpapi/上传/正向 WS 的引擎注册
// 先于创建（首屏 GUI 保障），按请求经 Api()/ApiV2() 懒读快照。
type runtimeState struct {
	mu           sync.RWMutex
	api          openapi.OpenAPI
	apiV2        openapi.OpenAPI
	wsClients    []*wsclient.WebSocketClient
	processor    *Processor.Processors
	ready        atomic.Bool // 启动序列已完成（/readyz 判据）
	shuttingDown atomic.Bool // 已进入关闭流程（/readyz 恒 503）
	qqInitErr    string      // QQ 侧初始化失败原因（token/WS 信息/登录），空表示无失败
}

// SetQQInitError 记录 QQ 侧初始化失败（token 获取/WS 信息/登录失败）；空串表示清除。
func (s *runtimeState) SetQQInitError(msg string) {
	s.mu.Lock()
	s.qqInitErr = msg
	s.mu.Unlock()
}

// QQInitError 返回 QQ 侧初始化失败原因（空串表示无失败）。
func (s *runtimeState) QQInitError() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.qqInitErr
}

// MarkReady 标记启动序列完成（/readyz 转为就绪）。
func (s *runtimeState) MarkReady() { s.ready.Store(true) }

// MarkShuttingDown 标记进入关闭流程（/readyz 永远 503 shutting_down）。
func (s *runtimeState) MarkShuttingDown() { s.shuttingDown.Store(true) }

// Ready 报告启动序列是否已完成。
func (s *runtimeState) Ready() bool { return s.ready.Load() }

// ShuttingDown 报告是否已进入关闭流程。
func (s *runtimeState) ShuttingDown() bool { return s.shuttingDown.Load() }

// SetApi 发布 apiv1/apiv2（创建成功后立即写入，供各端点按请求懒读）。
func (s *runtimeState) SetApi(api, apiV2 openapi.OpenAPI) {
	s.mu.Lock()
	s.api = api
	s.apiV2 = apiV2
	s.mu.Unlock()
}

// Api 返回 apiv1 快照（未发布时为 nil）。
func (s *runtimeState) Api() openapi.OpenAPI {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.api
}

// ApiV2 返回 apiv2 快照（未发布时为 nil；webui messages 端点据此回 503 "api not available"）。
func (s *runtimeState) ApiV2() openapi.OpenAPI {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.apiV2
}

// Set 覆盖反向 WS 客户端列表与 processor。
func (s *runtimeState) Set(clients []*wsclient.WebSocketClient, proc *Processor.Processors) {
	s.mu.Lock()
	s.wsClients = clients
	s.processor = proc
	s.mu.Unlock()
}

// Processor 返回当前 processor（未注入时为 nil）。
func (s *runtimeState) Processor() *Processor.Processors {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.processor
}

// ReadyzHandler 就绪检查端点：正在关闭立即 503 shutting_down；否则按组件判定，
// 未就绪回 503 并列出 reasons，就绪回 200。与 /healthz（仅反映进程存活）语义区分。
func ReadyzHandler(c *gin.Context) {
	appRuntime.ReadyzHandler(c)
}

// ReadyzHandler 以该 runtimeState 为准输出 /readyz 响应。
func (s *runtimeState) ReadyzHandler(c *gin.Context) {
	if s.ShuttingDown() {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"ready":  false,
			"reason": "shutting_down",
		})
		return
	}

	// 会话计数反映连接现状，不参与 ready 判定
	var reverseWS, forwardWS int
	for _, info := range wsclient.Default.List() {
		switch info.Kind {
		case "reverse_ws":
			reverseWS++
		case "forward_ws":
			forwardWS++
		}
	}

	qqConfigured := config.GetAppID() != 12345
	qqAPIReady := s.ApiV2() != nil
	processorReady := s.Processor() != nil
	qqInitErr := s.QQInitError()
	webuiEnabled := !config.GetDisableWebui() && config.GetFrpPort() == "0"

	ready := s.Ready() && (!qqConfigured || (qqInitErr == "" && qqAPIReady && processorReady))
	if !ready {
		reasons := make([]string, 0, 4)
		if !s.Ready() {
			reasons = append(reasons, "startup_not_complete")
		}
		if qqConfigured && qqInitErr != "" {
			// 登录失败单独给出原因码（me 获取失败记为 login: 前缀），其余 QQ 初始化失败归 qq_init_failed
			if strings.HasPrefix(qqInitErr, "login:") {
				reasons = append(reasons, "qq_login_failed")
			} else {
				reasons = append(reasons, "qq_init_failed")
			}
		}
		if qqConfigured && !qqAPIReady {
			reasons = append(reasons, "qq_api_not_ready")
		}
		if qqConfigured && !processorReady {
			reasons = append(reasons, "processor_not_ready")
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"ready":               false,
			"reasons":             reasons,
			"config_loaded":       true,
			"webui_enabled":       webuiEnabled,
			"http_ready":          true,
			"qq_configured":       qqConfigured,
			"qq_api_ready":        qqAPIReady,
			"processor_ready":     processorReady,
			"reverse_ws_sessions": reverseWS,
			"forward_ws_sessions": forwardWS,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ready":               true,
		"config_loaded":       true,
		"webui_enabled":       webuiEnabled,
		"http_ready":          true,
		"qq_configured":       qqConfigured,
		"qq_api_ready":        qqAPIReady,
		"processor_ready":     processorReady,
		"reverse_ws_sessions": reverseWS,
		"forward_ws_sessions": forwardWS,
	})
}

// appRuntime 是 runtimeState 的全局实例：main 启动序列 / 会话 provider / 正向 WS 动态
// wrapper / 关闭路径共用。
var appRuntime = &runtimeState{}

// webuiSessionProvider 把统一会话管理器 wsclient.Default 的快照映射为 WebUI 会话视图：
// 反向 WS（New 成功后自动注册）与正向 WS（连接时注册、退出注销）都在其中。
type webuiSessionProvider struct{}

func (sp *webuiSessionProvider) Sessions() []webui.SessionView {
	infos := wsclient.Default.List()
	views := make([]webui.SessionView, 0, len(infos))
	for _, info := range infos {
		view := webui.SessionView{
			ID:           info.ID,
			Kind:         info.Kind,
			BotID:        info.BotID,
			Connected:    info.Connected,
			Reconnecting: info.Reconnecting,
			State:        string(info.State),
			LastError:    info.LastError,
			Stats: webui.SessionStats{
				Sent:              info.Stats.Sent,
				Received:          info.Stats.Received,
				SendFailures:      info.Stats.SendFailures,
				Dropped:           info.Stats.Dropped,
				ReconnectAttempts: info.Stats.ReconnectAttempts,
				LastMessageAt:     info.Stats.LastMessageAt,
			},
		}
		// 正向 WS 只展示对端地址（RemoteAddr）；反向 WS 展示脱敏端点（Endpoint）
		if info.Kind == "forward_ws" {
			view.RemoteAddr = info.Endpoint
		} else {
			view.Endpoint = info.Endpoint
		}
		views = append(views, view)
	}
	return views
}

func (sp *webuiSessionProvider) Kill(id string) bool {
	err := wsclient.Default.Disconnect(id)
	if err == nil {
		return true
	}
	if errors.Is(err, wsclient.ErrSessionNotFound) {
		return false
	}
	// 会话存在但断开失败：仍按「已找到」返回 true（WebUI 端点无单独失败通道），错误记日志
	mylog.Printf("webui: 断开会话 %s 失败: %v", id, err)
	return true
}

func (sp *webuiSessionProvider) Reconnect(id string) (bool, error) {
	err := wsclient.Default.Reconnect(id)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, wsclient.ErrSessionNotFound) {
		return false, nil
	}
	// 含 ErrNotReconnectable（如正向 WS）：会话存在但不能重连
	return true, err
}

// goEvent 在独立 goroutine 中执行事件处理：单个事件 panic 只落盘，不影响进程与其他事件。
func goEvent(scope string, fn func()) {
	go func() {
		defer mylog.RecoverPanic(scope)
		fn()
	}()
}

func runWithTimer(eventName string, fn func()) {
	go func() {
		defer mylog.RecoverPanic("event." + eventName)
		start := time.Now()
		fn()
		elapsed := time.Since(start)
		threshold := time.Duration(config.GetLogSlowEventThresholdMS()) * time.Millisecond
		if elapsed > threshold {
			mylog.IncrementSlowEvents()
			mylog.Warnf("[SLOW] Event %s took %v (threshold: %v)", eventName, elapsed, threshold)
		}
	}()
}

// ReadyHandler 自定义 ReadyHandler 感知连接成功事件
func ReadyHandler() event.ReadyHandler {
	return func(event *dto.WSPayload, data *dto.WSReadyData) {
		log.Println("连接成功,ready event receive: ", data)
	}
}

// ErrorNotifyHandler 处理当 ws 链接发送错误的事件
func ErrorNotifyHandler() event.ErrorNotifyHandler {
	return func(err error) {
		log.Println("error notify receive: ", err)
	}
}

// InteractionHandler 处理内联交互事件
func InteractionHandler() event.InteractionEventHandler {
	return func(event *dto.WSPayload, data *dto.WSInteractionData) error {
		mylog.Printf("收到按钮回调:%v", data)
		goEvent("event.Interaction", func() { p.ProcessInlineSearch(data) })
		return nil
	}
}

// GroupATMessageEventHandler 实现处理 群at 消息的回调
func GroupATMessageEventHandler() event.GroupATMessageEventHandler {
	return func(event *dto.WSPayload, data *dto.WSGroupATMessageData) error {
		// 敏感词过滤必须先于 ProcessGroupMessage：nickname/card 由 author 合成，过滤晚于合成等于没过滤
		if config.GetEnableChangeWord() {
			data.Content = acnode.CheckWordIN(data.Content)
		}
		Processor.FilterAuthorFields(data.Author)

		runWithTimer("GroupATMessage", func() {
			p.ProcessGroupMessage(data)
		})

		if !config.GetDisableErrorChan() {
			botstats.RecordMessageReceived()
		}

		return nil
	}
}

// C2CMessageEventHandler 实现处理 群私聊 消息的回调
func C2CMessageEventHandler() event.C2CMessageEventHandler {
	return func(event *dto.WSPayload, data *dto.WSC2CMessageData) error {
		// 敏感词过滤必须先于 ProcessC2CMessage：nickname 由 author 合成，过滤晚于合成等于没过滤
		if config.GetEnableChangeWord() {
			data.Content = acnode.CheckWordIN(data.Content)
		}
		Processor.FilterAuthorFields(data.Author)

		runWithTimer("C2CMessage", func() {
			p.ProcessC2CMessage(data)
		})

		if !config.GetDisableErrorChan() {
			botstats.RecordMessageReceived()
		}

		return nil
	}
}

// GroupAddRobotEventHandler 实现处理 群机器人新增 事件的回调
func GroupAddRobotEventHandler() event.GroupAddRobotEventHandler {
	return func(event *dto.WSPayload, data *dto.GroupAddBotEvent) error {
		goEvent("event.GroupAddRobot", func() { p.ProcessGroupAddBot(data) })
		return nil
	}
}

// GroupDelRobotEventHandler 实现处理 群机器人删除 事件的回调
func GroupDelRobotEventHandler() event.GroupDelRobotEventHandler {
	return func(event *dto.WSPayload, data *dto.GroupAddBotEvent) error {
		goEvent("event.GroupDelRobot", func() { p.ProcessGroupDelBot(data) })
		return nil
	}
}

// GroupMsgRejectHandler 实现处理 群请求关闭机器人主动推送 事件的回调
// 观测日志：官方已宣布 GROUP_MSG_REJECT 下线并合并为 GROUP_BOT_RECV_SCOPE_CHANGE（停推切换日未公布），
// 记录以便观测官方是否仍推旧事件；处理逻辑保留为兼容回退
func GroupMsgRejectHandler() event.GroupMsgRejectHandler {
	return func(event *dto.WSPayload, data *dto.GroupMsgRejectEvent) error {
		log.Printf("[观测] 收到已下线事件 GROUP_MSG_REJECT: group=%s op=%s event_id=%s", data.GroupOpenID, data.OpMemberOpenID, data.EventID)
		goEvent("event.GroupMsgReject", func() { p.ProcessGroupMsgReject(data) })
		return nil
	}
}

// GroupMsgReceiveHandler 实现处理 群请求开启机器人主动推送 事件的回调
// 观测日志：官方已宣布 GROUP_MSG_RECEIVE 下线并合并为 GROUP_BOT_RECV_SCOPE_CHANGE（停推切换日未公布），
// 记录以便观测官方是否仍推旧事件；处理逻辑保留为兼容回退
func GroupMsgReceiveHandler() event.GroupMsgReceiveHandler {
	return func(event *dto.WSPayload, data *dto.GroupMsgReceiveEvent) error {
		log.Printf("[观测] 收到已下线事件 GROUP_MSG_RECEIVE: group=%s op=%s event_id=%s", data.GroupOpenID, data.OpMemberOpenID, data.EventID)
		goEvent("event.GroupMsgReceive", func() { p.ProcessGroupMsgRecive(data) })
		return nil
	}
}

// GroupBotRecvScopeChangeHandler 实现处理 群机器人接收消息范围变更 事件的回调
// （GROUP_BOT_RECV_SCOPE_CHANGE，旧 GROUP_MSG_RECEIVE/REJECT 的后继事件）
func GroupBotRecvScopeChangeHandler() event.GroupBotRecvScopeChangeEventHandler {
	return func(event *dto.WSPayload, data *dto.GroupBotRecvScopeChangeEvent) error {
		data.EventID = event.ID
		goEvent("event.GroupBotRecvScopeChange", func() { p.ProcessGroupBotRecvScopeChange(data) })
		return nil
	}
}

// GroupBotProactiveMsgChangeHandler 实现处理 群主动消息开关变更 事件的回调
func GroupBotProactiveMsgChangeHandler() event.GroupBotProactiveMsgChangeEventHandler {
	return func(event *dto.WSPayload, data *dto.GroupBotProactiveMsgChangeEvent) error {
		data.EventID = event.ID
		goEvent("event.GroupBotProactiveMsgChange", func() { p.ProcessGroupBotProactiveMsgChange(data) })
		return nil
	}
}

// GroupMemberRoleChangeHandler 实现处理 群成员角色变更 事件的回调
func GroupMemberRoleChangeHandler() event.GroupMemberRoleChangeEventHandler {
	return func(event *dto.WSPayload, data *dto.GroupMemberRoleChangeEvent) error {
		data.EventID = event.ID
		goEvent("event.GroupMemberRoleChange", func() { p.ProcessGroupMemberRoleChange(data) })
		return nil
	}
}

// GroupBotPermissionChangeHandler 实现处理 机器人管理员权限变更 事件的回调
func GroupBotPermissionChangeHandler() event.GroupBotPermissionChangeEventHandler {
	return func(event *dto.WSPayload, data *dto.GroupBotPermissionChangeEvent) error {
		data.EventID = event.ID
		goEvent("event.GroupBotPermissionChange", func() { p.ProcessGroupBotPermissionChange(data) })
		return nil
	}
}

// FriendAddEventHandler 实现处理 用户添加机器人 事件的回调
func FriendAddEventHandler() event.FriendAddEventHandler {
	return func(event *dto.WSPayload, data *dto.WSFriendAddData) error {
		// data.SceneParam 即为 generate_url_link 中的 callbackData
		goEvent("event.FriendAdd", func() { p.ProcessFriendAdd(data) })
		return nil
	}
}

// FriendDelEventHandler 实现处理 用户删除机器人 事件的回调
func FriendDelEventHandler() event.FriendDelEventHandler {
	return func(event *dto.WSPayload, data *dto.WSFriendDelData) error {
		goEvent("event.FriendDel", func() { p.ProcessFriendDel(data) })
		return nil
	}
}

// C2CMsgRejectHandler 实现处理 用户关闭机器人C2C消息推送 事件的回调
func C2CMsgRejectHandler() event.C2CMsgRejectHandler {
	return func(event *dto.WSPayload, data *dto.WSC2CMsgRejectData) error {
		goEvent("event.C2CMsgReject", func() { p.ProcessC2CMsgReject(data) })
		return nil
	}
}

// C2CMsgReceiveHandler 实现处理 用户开启机器人C2C消息推送 事件的回调
func C2CMsgReceiveHandler() event.C2CMsgReceiveHandler {
	return func(event *dto.WSPayload, data *dto.WSC2CMsgReceiveData) error {
		goEvent("event.C2CMsgReceive", func() { p.ProcessC2CMsgReceive(data) })
		return nil
	}
}

// GroupMemberAddEventHandler 实现处理 群成员新增 事件的回调
func GroupMemberAddEventHandler() event.GroupMemberAddEventHandler {
	return func(event *dto.WSPayload, data *dto.GroupMemberEvent) error {
		data.EventID = event.ID
		goEvent("event.GroupMemberAdd", func() { p.ProcessGroupMember(data, "GROUP_MEMBER_ADD") })
		return nil
	}
}

// GroupMemberRemoveEventHandler 实现处理 群成员移除 事件的回调
func GroupMemberRemoveEventHandler() event.GroupMemberRemoveEventHandler {
	return func(event *dto.WSPayload, data *dto.GroupMemberEvent) error {
		goEvent("event.GroupMemberRemove", func() { p.ProcessGroupMember(data, "GROUP_MEMBER_REMOVE") })
		return nil
	}
}

// GroupJoinRequestEventHandler 实现处理 用户申请加群 事件的回调
func GroupJoinRequestEventHandler() event.GroupJoinRequestEventHandler {
	return func(event *dto.WSPayload, data *dto.GroupJoinRequestEvent) error {
		data.EventID = event.ID
		goEvent("event.GroupJoinRequest", func() { p.ProcessGroupJoinRequest(data) })
		return nil
	}
}

func getHandlerByName(handlerName string) (interface{}, bool) {
	switch handlerName {
	case "ReadyHandler": //连接成功
		return ReadyHandler(), true
	case "ErrorNotifyHandler": //连接关闭
		return ErrorNotifyHandler(), true
	case "InteractionHandler": //添加频道互动回应
		return InteractionHandler(), true
	case "GroupATMessageEventHandler": //群at信息
		return GroupATMessageEventHandler(), true
	case "C2CMessageEventHandler": //群私聊
		return C2CMessageEventHandler(), true
	case "GroupAddRobotEventHandler": //群添加机器人
		return GroupAddRobotEventHandler(), true
	case "GroupDelRobotEventHandler": //群删除机器人
		return GroupDelRobotEventHandler(), true
	case "GroupMsgRejectHandler": //群请求关闭机器人主动推送
		return GroupMsgRejectHandler(), true
	case "GroupMsgReceiveHandler": //群请求开启机器人主动推送
		return GroupMsgReceiveHandler(), true
	case "GroupBotRecvScopeChangeHandler": //群机器人接收消息范围变更（旧 GROUP_MSG_RECEIVE/REJECT 后继）
		return GroupBotRecvScopeChangeHandler(), true
	case "GroupBotProactiveMsgChangeHandler": //群主动消息开关变更
		return GroupBotProactiveMsgChangeHandler(), true
	case "GroupMemberRoleChangeHandler": //群成员角色变更
		return GroupMemberRoleChangeHandler(), true
	case "GroupBotPermissionChangeHandler": //机器人管理员权限变更
		return GroupBotPermissionChangeHandler(), true
		// [新增] 下面是补全的4个用户/C2C相关事件
	case "FriendAddEventHandler": //用户添加机器人
		return FriendAddEventHandler(), true
	case "FriendDelEventHandler": //用户删除机器人
		return FriendDelEventHandler(), true
	case "C2CMsgRejectHandler": //用户请求关闭机器人C2C主动推送
		return C2CMsgRejectHandler(), true
	case "C2CMsgReceiveHandler": //用户请求开启机器人C2C主动推送
		return C2CMsgReceiveHandler(), true
	case "GroupMessageEventHandler": // 普通群消息（无需@）
		return GroupMessageEventHandler(), true
	case "GroupMemberAddEventHandler": // 群成员新增
		return GroupMemberAddEventHandler(), true
	case "GroupMemberRemoveEventHandler": // 群成员移除
		return GroupMemberRemoveEventHandler(), true
	case "GroupJoinRequestEventHandler": // 入群申请事件
		return GroupJoinRequestEventHandler(), true
	default:
		log.Printf("Unknown handler: %s\n", handlerName)
		return nil, false
	}
}

func applyDisallowedIntentPolicy(intent dto.Intent, enabledHandlers map[string]bool) dto.Intent {
	if !config.GetSuppressDisallowedIntents() {
		return intent
	}

	before := intent
	var suppressed []string

	groupMemberIntent := dto.EventToIntent(dto.EventGroupMemberAdd, dto.EventGroupMemberRemove)
	if enabledHandlers["GroupMemberAddEventHandler"] || enabledHandlers["GroupMemberRemoveEventHandler"] {
		if intent&groupMemberIntent != 0 {
			intent &^= groupMemberIntent
			suppressed = append(suppressed, fmt.Sprintf("GroupMemberAdd/Remove=%d", groupMemberIntent))
		}
	}

	groupMessageIntent := dto.EventToIntent(dto.EventGroupMessageCreate)
	if enabledHandlers["GroupMessageEventHandler"] && intent&groupMessageIntent != 0 {
		if hasAnyHandler(enabledHandlers,
			"GroupATMessageEventHandler",
			"C2CMessageEventHandler",
			"GroupAddRobotEventHandler",
			"GroupDelRobotEventHandler",
			"GroupMsgRejectHandler",
			"GroupMsgReceiveHandler",
			"FriendAddEventHandler",
			"FriendDelEventHandler",
			"C2CMsgRejectHandler",
			"C2CMsgReceiveHandler",
			"GroupJoinRequestEventHandler",
		) {
			log.Printf("suppress_disallowed_intents: GroupMessageEventHandler 仅注册本地处理器，复用现有 IntentGroupMessages=%d", groupMessageIntent)
		} else {
			intent &^= groupMessageIntent
			suppressed = append(suppressed, fmt.Sprintf("GroupMessageEventHandler/IntentGroupMessages=%d", groupMessageIntent))
		}
	}

	if len(suppressed) > 0 {
		log.Printf("suppress_disallowed_intents: 已从 Identify intents 屏蔽 %s，before=%d after=%d", strings.Join(suppressed, ", "), before, intent)
	}
	return intent
}

func hasAnyHandler(enabledHandlers map[string]bool, names ...string) bool {
	for _, name := range names {
		if enabledHandlers[name] {
			return true
		}
	}
	return false
}

// allEmpty checks if all the strings in the slice are empty.
func allEmpty(addresses []string) bool {
	for _, addr := range addresses {
		if addr != "" {
			return false
		}
	}
	return true
}

// tidyConfig 是 -tidy 维护路径：先原地迁移（与启动同源 MigrateFile，幂等），再做结构体重写清理。
// 不先迁移的话，v1 配置的改名键与 v2 键名不匹配，会在结构体重写时被清零
// （原文件仍有 tidy 备份 config<日期>.yml 可恢复，但清理出的当前配置缺键）。
// 两步路径固定为 CWD 相对 config.yml（config.CreateAndWriteConfigTemp 的契约）。
func tidyConfig() error {
	if err := configbootstrap.MigrateFile(config.ConfigPath()); err != nil {
		return err
	}
	return config.CreateAndWriteConfigTemp()
}

// setupConfigWatcher 启动配置热重载 watcher，返回停止函数（关闭 watcher 并让监听协程退出）。
func setupConfigWatcher(configFilePath string) func() {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Fatalf("Error setting up watcher: %v", err)
	}

	// 同时监听配置文件与其父目录：
	// - 文件监听覆盖手动原地编辑（Linux inotify 按 inode 监听）；
	// - 目录监听覆盖 rename-over 落盘（SaveConfigContent 用 os.Rename 原子写）：
	//   Linux 上替换会使旧 inode 的监听死亡（IN_DELETE_SELF 后记录被清理），目录监听则存活；
	//   Windows 上文件监听本就是父目录监听+名称过滤，rename-over 事件只经目录掩码发出。
	if err := watcher.Add(configFilePath); err != nil {
		log.Fatalf("Error adding watcher: %v", err)
	}
	if err := watcher.Add(filepath.Dir(configFilePath)); err != nil {
		log.Fatalf("Error adding watcher: %v", err)
	}

	done := make(chan struct{})

	// Start the goroutine to handle file system events.
	go func() {
		defer mylog.RecoverPanic("config.watcher")
		defer watcher.Close()
		for {
			select {
			case <-done:
				return
			case event, ok := <-watcher.Events:
				if !ok {
					return // Exit if channel is closed.
				}
				// 目录监听的事件名形如 "./config.yml"，需 Clean 后比较
				if filepath.Clean(event.Name) != filepath.Clean(configFilePath) {
					continue
				}
				if event.Op&fsnotify.Write != 0 {
					fmt.Println("检测到配置文件变动:", event.Name)
					reloadConfigFile(configFilePath)
				}
				if event.Op&fsnotify.Create != 0 {
					// 同名新文件落盘（rename-over 替换或重建）：文件监听可能已死，
					// 先重载，再 Remove+Add 把文件监听重挂到新 inode，保证后续手动原地编辑仍可见
					fmt.Println("检测到配置文件被替换:", event.Name)
					reloadConfigFile(configFilePath)
					_ = watcher.Remove(configFilePath) // 清理旧监听记录；不存在时返回 ErrNonExistentWatch，可安全忽略
					if err := watcher.Add(configFilePath); err != nil {
						log.Printf("config watcher: 重挂文件监听失败: %v", err)
					}
				}
			case err, ok := <-watcher.Errors:
				if !ok {
					return // Exit if channel is closed.
				}
				log.Println("Watcher error:", err)
			}
		}
	}()

	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() { close(done) })
	}
}

// reloadConfigFile 按与启动同源的路径重载配置：先迁移（幂等，防止运行中把 v1 备份
// 恢复回 config.yml 时非严格 yaml 静默丢失改名键），再加载。
// 迁移失败时记录日志并跳过本次重载，避免带缺键的 v1/损坏配置覆盖内存中的有效配置。
func reloadConfigFile(configFilePath string) {
	if err := configbootstrap.MigrateFile(configFilePath); err != nil {
		log.Printf("config: 迁移失败，跳过本次重载: %v", err)
		return
	}
	if _, err := config.LoadConfig(configFilePath, true); err != nil {
		log.Printf("config: 重载失败: %v", err)
	}
}

// 过滤敏感头列表，转发时排除这些 Header
var sensitiveHeaders = map[string]bool{
	"authorization":   true,
	"cookie":          true,
	"set-cookie":      true,
	"x-token":         true,
	"x-signature":     true,
	"x-signature-256": true,
}

var unionWebhookHTTPClient = &http.Client{Timeout: 5 * time.Second}

// 包装器：在执行原有处理器前，抓取 Body；在本地处理器运行的同时，异步原样转发到 UnionWebhook。
func UnionFanout(base gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 1) 限制并缓存原始请求体，避免转发前无界 io.ReadAll。
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, server.MaxWebhookBodyBytes)
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			if _, ok := err.(*http.MaxBytesError); ok {
				c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			} else {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "read body failed"})
			}
			return
		}
		// 2) 复位 Body 给本地处理链使用
		c.Request.Body = io.NopCloser(bytes.NewReader(body))

		// 3) 异步转发一份到 UnionWebhook（若配置非空）
		if uw := config.GetUnionWebhook(); uw != "" && uw != "0" {
			method := c.Request.Method
			headers := c.Request.Header.Clone() // 原样复制请求头

			// 过滤敏感头，避免泄露 Authorization、Cookie 等凭证
			for k := range headers {
				if sensitiveHeaders[strings.ToLower(k)] {
					delete(headers, k)
				}
			}

			go func(method, url string, headers http.Header, payload []byte) {
				defer mylog.RecoverPanic("union.fanout")

				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()

				req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(payload))
				if err != nil {
					return
				}
				// 复制过滤后的请求头
				for k, vs := range headers {
					for _, v := range vs {
						req.Header.Add(k, v)
					}
				}
				// 发起转发（忽略返回结果，不影响主流程）
				_, _ = unionWebhookHTTPClient.Do(req)
			}(method, uw, headers, body)
		}

		// 4) 继续执行原有处理器（本地业务逻辑）
		base(c)
	}
}

// GroupMessageEventHandler 实现处理 GROUP_MESSAGE_CREATE 事件（QQ 全量群消息）的回调
// 注意：QQ 平台在 GROUP_MESSAGE_CREATE 中也可能包含 @Bot 的原文，
// 后续 ProcessGroupNormalMessage 中的 RevertTransformedText 会统一处理。
func GroupMessageEventHandler() event.GroupMessageEventHandler {
	return func(event *dto.WSPayload, data *dto.WSGroupMessageData) error {
		// 检查是否包含 @Bot 的提及
		hasAtBot := false
		for _, mention := range data.Mentions {
			if mention.IsYou || mention.Bot {
				hasAtBot = true
				break
			}
		}
		// author 缺失时日志按空值记录，不伪造发送者
		authorID := ""
		if data.Author != nil {
			authorID = data.Author.ID
		}
		if hasAtBot {
			mylog.Printf("[GroupMessageEventHandler] 收到群消息(ID=%v, from=%v, content=%v)", data.ID, authorID, data.Content)
		} else {
			mylog.Printf("[GroupMessageEventHandler] 收到非@群消息(ID=%v, from=%v, content=%v)", data.ID, authorID, data.Content)
		}
		if config.GetEnableChangeWord() {
			data.Content = acnode.CheckWordIN(data.Content)
		}
		Processor.FilterAuthorFields(data.Author)
		runWithTimer("GroupMessage", func() {
			p.ProcessGroupNormalMessage(data)
		})
		if !config.GetDisableErrorChan() {
			botstats.RecordMessageReceived()
		}
		return nil
	}
}

func MetricsHandler(c *gin.Context) {
	c.Header("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

	msgRecv := atomic.LoadUint64(&mylog.MetricMsgReceived)
	msgSent := atomic.LoadUint64(&mylog.MetricMsgSent)
	errCount := atomic.LoadUint64(&mylog.MetricErrorCount)
	slowEvents := atomic.LoadUint64(&mylog.MetricSlowEvents)

	uptime := time.Since(mylog.StartTime).Seconds()

	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	memAlloc := m.Alloc

	output := fmt.Sprintf(
		"# HELP gensokyo_uptime_seconds Uptime of the bot in seconds.\n"+
			"# TYPE gensokyo_uptime_seconds gauge\n"+
			"gensokyo_uptime_seconds %.2f\n"+
			"# HELP gensokyo_messages_received_total Total number of received messages.\n"+
			"# TYPE gensokyo_messages_received_total counter\n"+
			"gensokyo_messages_received_total %d\n"+
			"# HELP gensokyo_messages_sent_total Total number of sent messages.\n"+
			"# TYPE gensokyo_messages_sent_total counter\n"+
			"gensokyo_messages_sent_total %d\n"+
			"# HELP gensokyo_errors_total Total number of log errors.\n"+
			"# TYPE gensokyo_errors_total counter\n"+
			"gensokyo_errors_total %d\n"+
			"# HELP gensokyo_slow_events_total Total number of slow processing events.\n"+
			"# TYPE gensokyo_slow_events_total counter\n"+
			"gensokyo_slow_events_total %d\n"+
			"# HELP gensokyo_memory_allocated_bytes Memory currently allocated in bytes.\n"+
			"# TYPE gensokyo_memory_allocated_bytes gauge\n"+
			"gensokyo_memory_allocated_bytes %d\n",
		uptime, msgRecv, msgSent, errCount, slowEvents, memAlloc,
	)

	// 真实运行统计：WS 会话聚合（wsclient.Default）+ Webhook 队列/丢弃/死信（WebhookHandler.Stats）
	var wsSent, wsRecv, wsFail, wsDrop, wsReconnect uint64
	var wsSessions int
	for _, info := range wsclient.Default.List() {
		wsSessions++
		wsSent += info.Stats.Sent
		wsRecv += info.Stats.Received
		wsFail += info.Stats.SendFailures
		wsDrop += info.Stats.Dropped
		wsReconnect += info.Stats.ReconnectAttempts
	}
	wh := server.WebhookStats{}
	if metricsWebhookHandler != nil {
		wh = metricsWebhookHandler.Stats()
	}
	output += fmt.Sprintf(
		"# HELP gensokyo_ws_sessions Current managed WebSocket sessions.\n"+
			"# TYPE gensokyo_ws_sessions gauge\n"+
			"gensokyo_ws_sessions %d\n"+
			"# HELP gensokyo_ws_messages_sent_total Total WebSocket frames sent.\n"+
			"# TYPE gensokyo_ws_messages_sent_total counter\n"+
			"gensokyo_ws_messages_sent_total %d\n"+
			"# HELP gensokyo_ws_messages_received_total Total WebSocket frames received.\n"+
			"# TYPE gensokyo_ws_messages_received_total counter\n"+
			"gensokyo_ws_messages_received_total %d\n"+
			"gensokyo_ws_send_failures_total %d\n"+
			"gensokyo_ws_dropped_total %d\n"+
			"gensokyo_ws_reconnect_attempts_total %d\n"+
			"# HELP gensokyo_webhook_events_received_total Webhook events received (signed).\n"+
			"# TYPE gensokyo_webhook_events_received_total counter\n"+
			"gensokyo_webhook_events_received_total %d\n"+
			"# TYPE gensokyo_webhook_events_enqueued_total counter\n"+
			"gensokyo_webhook_events_enqueued_total %d\n"+
			"# TYPE gensokyo_webhook_events_duplicates_total counter\n"+
			"gensokyo_webhook_events_duplicates_total %d\n"+
			"# HELP gensokyo_webhook_events_rejected_total Webhook events rejected (queue full/closed, 503).\n"+
			"# TYPE gensokyo_webhook_events_rejected_total counter\n"+
			"gensokyo_webhook_events_rejected_total %d\n"+
			"# TYPE gensokyo_webhook_events_processed_total counter\n"+
			"gensokyo_webhook_events_processed_total %d\n"+
			"# TYPE gensokyo_webhook_events_failed_total counter\n"+
			"gensokyo_webhook_events_failed_total %d\n"+
			"# HELP gensokyo_webhook_queue_depth Current webhook queue depth.\n"+
			"# TYPE gensokyo_webhook_queue_depth gauge\n"+
			"gensokyo_webhook_queue_depth %d\n"+
			"# TYPE gensokyo_webhook_dlq_size gauge\n"+
			"gensokyo_webhook_dlq_size %d\n",
		wsSessions, wsSent, wsRecv, wsFail, wsDrop, wsReconnect,
		wh.Received, wh.Enqueued, wh.Duplicates, wh.Rejected, wh.Processed, wh.Failed, wh.QueueDepth, wh.DLQSize,
	)
	c.String(http.StatusOK, output)
}

// metricsWebhookHandler 由 main 在创建 WebhookHandler 时注入，供 /metrics 输出队列/丢弃/死信统计。
var metricsWebhookHandler *server.WebhookHandler

// newGinEngine 创建 HTTP 引擎（debug 时 gin.Default，否则 gin.New + Recovery），并禁用代理头信任：
// gin 默认信任任意 X-Forwarded-For（trustedProxies 0.0.0.0/0），会让登录/消息限流与审计 IP
// 可被伪造头绕过；反代部署需在代理层保留真实 Host / 从回环转发 X-Forwarded-Host。
func newGinEngine(debug bool) *gin.Engine {
	var e *gin.Engine
	if debug {
		e = gin.Default()
	} else {
		e = gin.New()
		e.Use(gin.Recovery())
	}
	_ = e.SetTrustedProxies(nil)
	return e
}

// listenTCP 同步绑定 TCP 监听地址（启动期 fail-fast 用）。
func listenTCP(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}

// HealthzHandler 存活探针（liveness）：进程存活即 200，不反映依赖是否就绪（就绪看 /readyz）。
func HealthzHandler(c *gin.Context) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	c.JSON(http.StatusOK, gin.H{
		"status":     "ok",
		"uptime":     time.Since(mylog.StartTime).Seconds(),
		"goroutines": runtime.NumGoroutine(),
		"memory_mb":  float64(m.Alloc) / 1024 / 1024,
	})
}

// newShutdownTrigger 返回统一关闭触发器的通道与投递函数：通道容量 1 + 非阻塞投递，
// 只有首个 reason 生效，后续调用（重复信号/WebUI 连点）直接丢弃且永不阻塞调用方。
func newShutdownTrigger() (chan string, func(string)) {
	ch := make(chan string, 1)
	trigger := func(reason string) {
		select {
		case ch <- reason:
		default:
		}
	}
	return ch, trigger
}

// webhookRouteHandler 包装 webhook 处理链：processor 未就绪时回 503 让 QQ 平台重试，
// 否则按原 UnionFanout → 验签/入队链处理。
func webhookRouteHandler(chain gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if appRuntime.Processor() == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "not ready"})
			return
		}
		chain(c)
	}
}

// forwardWSRouteHandler 正向 WS 动态 wrapper：按请求读 runtimeState 中的 processor 与
// apiv1/apiv2 快照；processor 未就绪时回 503，避免 WsHandlerWithDependencies 对 nil processor panic。
func forwardWSRouteHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		proc := appRuntime.Processor()
		if proc == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "processor not ready"})
			return
		}
		server.WsHandlerWithDependencies(appRuntime.Api(), appRuntime.ApiV2(), proc)(c)
	}
}

// runConfigCheck 执行 -check-config：只读校验配置文件（不迁移、不写盘），问题逐行输出到 out，
// 返回进程退出码（0 通过 / 1 存在阻断性问题）。
func runConfigCheck(path string, out io.Writer) int {
	report := configbootstrap.CheckFile(path)
	for _, issue := range report.Problems {
		if issue.Path != "" {
			fmt.Fprintf(out, "ERROR %s: %s\n", issue.Path, issue.Message)
		} else {
			fmt.Fprintf(out, "ERROR: %s\n", issue.Message)
		}
	}
	for _, w := range report.Warnings {
		if w.Path != "" {
			fmt.Fprintf(out, "WARN %s: %s\n", w.Path, w.Message)
		} else {
			fmt.Fprintf(out, "WARN: %s\n", w.Message)
		}
	}
	for _, key := range report.Unknown {
		fmt.Fprintf(out, "WARN unknown key: %s\n", key)
	}
	if !report.OK() {
		fmt.Fprintf(out, "config check: FAILED (%d problems)\n", len(report.Problems))
		return 1
	}
	fmt.Fprintln(out, "config check: OK")
	return 0
}

// runConfigBackup 执行 -config-backup：为当前配置生成备份并输出备份名。
func runConfigBackup(path string, out io.Writer) int {
	info, err := configbootstrap.BackupFile(path)
	if err != nil {
		fmt.Fprintf(out, "config backup failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "config backup: %s (%d bytes)\n", info.Name, info.Size)
	return 0
}

// runConfigRestore 执行 -config-restore：从指定备份名恢复配置（恢复前先校验并备份当前文件）。
func runConfigRestore(path, name string, out io.Writer) int {
	if err := configbootstrap.RestoreBackup(path, name); err != nil {
		fmt.Fprintf(out, "config restore failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "config restored from: %s\n", name)
	return 0
}

// runConfigDiff 执行 -config-diff：输出当前配置与指定文件的差异预览（只读，不写盘）。
func runConfigDiff(path, other string, out io.Writer) int {
	current, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(out, "config diff failed: read current: %v\n", err)
		return 1
	}
	proposed, err := os.ReadFile(other)
	if err != nil {
		fmt.Fprintf(out, "config diff failed: read proposed: %v\n", err)
		return 1
	}
	diff, err := configbootstrap.DiffConfig(current, proposed)
	if err != nil {
		fmt.Fprintf(out, "config diff failed: %v\n", err)
		return 1
	}
	fmt.Fprint(out, diff)
	return 0
}

// extractTraceID 从错误文本中提取 traceID:xxx 子串,未找到时返回空串(简单切割,不引入正则)
func extractTraceID(errText string) string {
	const key = "traceID:"
	idx := strings.Index(errText, key)
	if idx < 0 {
		return ""
	}
	rest := errText[idx+len(key):]
	// trace id 以空格/逗号等分隔符结束,取到下一个分隔符为止
	end := strings.IndexAny(rest, " ,\r\n\t")
	if end < 0 {
		return strings.TrimSpace(rest)
	}
	return rest[:end]
}

// botDetailsErrorHint 根据获取机器人详情失败的错误文本输出针对性排障指引,
// 命中官方错误码时给出对应方案,附带 trace_id 便于官方排查
func botDetailsErrorHint(err error) string {
	hint := "获取机器人信息失败,请检查 config.yml 中 appid 与 client_secret 是否正确(动态 AccessToken 模式无需填写 token 字段)"
	if err == nil {
		return hint
	}
	errText := err.Error()
	switch {
	case strings.Contains(errText, "11245"):
		hint = "检测到官方已禁用固定Token(11245)：当前程序使用 appid+client_secret 自动获取动态 AccessToken，无需手动填写 token 字段；若仍失败请确认已升级到使用 api.bot.qq.com 域名的新版本构建"
	case strings.Contains(errText, "11243"):
		hint = "AccessToken 鉴权被拒(11243)：请到 QQ 开放平台核对 appid 与 client_secret 是否正确/轮换"
	}
	if traceID := extractTraceID(errText); traceID != "" {
		hint += " (trace_id:" + traceID + ")"
	}
	return hint
}

func shouldStartQQGateway(settings *structs.Settings) bool {
	return settings != nil && !settings.DisableWS
}

func registerTextIntentHandlers(names []string) (dto.Intent, map[string]bool) {
	var intent dto.Intent
	enabled := make(map[string]bool, len(names))
	for _, handlerName := range names {
		handler, ok := getHandlerByName(handlerName)
		if !ok {
			log.Printf("Unknown handler: %s\n", handlerName)
			continue
		}
		enabled[handlerName] = true
		intent |= websocket.RegisterHandlers(handler)
	}
	return intent, enabled
}
