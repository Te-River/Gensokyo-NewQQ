package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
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
	webui.SetConfigPath(configPath)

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

	// 配置热重载
	go setupConfigWatcher(configPath)

	sys.SetTitle(conf.Settings.Title)
	webuiURL := config.ComposeWebUIURL(conf.Settings.Lotus)     // 调用函数获取URL
	webuiURLv2 := config.ComposeWebUIURLv2(conf.Settings.Lotus) // 调用函数获取URL

	var api openapi.OpenAPI
	var apiV2 openapi.OpenAPI
	var wsClients []*wsclient.WebSocketClient
	var nologin bool
	var meFetchErr error // 保存获取机器人详情失败的原始错误,供登录失败红字提示复用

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
	// 注入 WebUI 会话 provider：读取 runtimeState 快照——反向 WS 在 dial 完成后渐现，
	// 正向 WS 随连接动态增删渐现；获取机器人详情失败时 processor 为 nil，正向侧自然为空。
	webui.SetSessionProvider(&webuiSessionProvider{state: appRuntime})

	//图片上传 调用次数限制
	rateLimiter := server.NewRateLimiter()
	// 根据 lotus 的值选择端口
	var serverPort string
	if !conf.Settings.Lotus {
		serverPort = conf.Settings.Port
	} else {
		serverPort = conf.Settings.BackupPort
	}
	var r *gin.Engine
	var hr *gin.Engine
	if config.GetDeveloperLog() { // 是否启动调试状态
		r = gin.Default()
		hr = gin.Default()
	} else {
		r = gin.New()
		r.Use(gin.Recovery()) // 添加恢复中间件，但不添加日志中间件
		hr = gin.New()
		hr.Use(gin.Recovery())
	}
	// 未启用 gRPC（Lotus 模式）时注册 HTTP IDMap 查询路由；启用时由 initLotusGrpc 接管（调用已移至机器人协程启动之后）
	if !conf.Settings.LotusGrpc {
		r.GET("/getid", server.IDMapAuthMiddleware(), server.GetIDHandler)
	}

	// Webhook 处理器（messageQueue 容量 5000）；消费协程在 SetInbound 之后启动（见下），缓冲启动窗口期事件
	webhookHandler := server.NewWebhookHandler(5000)

	uploadAuth := server.UploadAuthMiddleware()

	r.GET("/updateport", uploadAuth, server.HandleIpupdate)
	r.POST("/delpic", uploadAuth, server.DeleteImageHandler(rateLimiter))
	r.GET("/healthz", uploadAuth, HealthzHandler)
	r.GET("/readyz", uploadAuth, HealthzHandler)
	r.GET("/metrics", uploadAuth, MetricsHandler)
	r.POST("/uploadpic", uploadAuth, server.UploadBase64ImageHandler(rateLimiter))
	r.POST("/uploadpicv2", uploadAuth, server.UploadBase64ImageHandlerV2(rateLimiter, appRuntime.ApiV2))
	r.POST("/uploadrecord", uploadAuth, server.UploadBase64RecordHandler(rateLimiter))
	// 使用 CreateHandleValidation，传入 WebhookHandler 实例
	server.InitPrivateKey(conf.Settings.ClientSecret)
	//r.POST("/"+conf.Settings.WebhookPath, server.CreateHandleValidationSafe(webhookHandler))

	r.POST("/"+conf.Settings.WebhookPath, UnionFanout(server.CreateHandleValidationSafe(webhookHandler)))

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
			// 动态 wrapper：按请求读 runtimeState 中的 processor 与 apiv1/apiv2 快照
			// （纯工厂按请求调用，签名不变），启动窗口期与反向 WS dial 完成后的更替
			// 对连接透明，无需重注册路由。
			if wspath == "nil" {
				r.GET("", func(c *gin.Context) {
					server.WsHandlerWithDependencies(appRuntime.Api(), appRuntime.ApiV2(), appRuntime.Processor())(c)
				})
				mylog.Println("正向ws启动成功,监听0.0.0.0:" + serverPort + "请注意设置ws_server_token(可空),并对外放通端口...")
			} else {
				r.GET("/"+wspath, func(c *gin.Context) {
					server.WsHandlerWithDependencies(appRuntime.Api(), appRuntime.ApiV2(), appRuntime.Processor())(c)
				})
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
	// 在一个新的goroutine中启动主服务器
	go func() {
		if serverPort == "443" || conf.Settings.ForceSSL {
			// 使用HTTPS
			crtPath := config.GetCrtPath()
			keyPath := config.GetKeyPath()
			if crtPath == "" || keyPath == "" {
				log.Fatalf("crt or key path is missing for HTTPS")
				return
			}
			if err := httpServer.ListenAndServeTLS(crtPath, keyPath); err != nil && err != http.ErrServerClosed {
				log.Fatalf("listen (HTTPS): %s\n", err)
			}
		} else {
			// 使用HTTP
			if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("listen: %s\n", err)
			}
		}
	}()

	// 如果主服务器使用443端口或conf.Settings.ForceSSL为true，同时在一个新的goroutine中启动conf.Settings.HttpPortAfterSSL端口的HTTP服务器
	if serverPort == "443" || conf.Settings.ForceSSL {
		go func() {
			// 创建另一个http.Server实例（用于conf.Settings.HttpPortAfterSSL端口）
			httpServerHttpPortAfterSSL := server.NewHTTPServer("0.0.0.0:"+conf.Settings.HttpPortAfterSSL, r)

			// 启动conf.Settings.HttpPortAfterSSL端口的HTTP服务器
			if err := httpServerHttpPortAfterSSL.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("listen (HTTP %s): %s\n", conf.Settings.HttpPortAfterSSL, err)
			}
		}()
	}
	// 创建 httpapi 的http server
	if http_api_address != "" {
		go func() {
			// 创建一个http.Server实例（Http Api服务器）
			httpServerHttpApi := server.NewHTTPServer(http_api_address, hr)
			// 使用HTTP
			if err := httpServerHttpApi.ListenAndServe(); err != nil && err != http.ErrServerClosed {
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
		if err := token.InitToken(ctx); err != nil {
			log.Fatalln(err)
		}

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
			qq.NewQQSender(api, apiV2),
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
			//创建idmap服务器 数据库
			idmap.InitializeDB()
			//创建botstats数据库
			botstats.InitializeDB()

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

			// 获取 websocket 信息 这里用哪一个api获取就是用哪一个api去连接ws
			// 测试群时候用api2 并且要注释掉api.me
			//似乎正式场景都可以用apiv2(群)的方式获取ws连接,包括频道的机器人
			//疑问: 为什么无法用apiv2的方式调用频道的getme接口,会报错
			wsInfo, err := apiV2.WS(ctx, nil, "")
			if err != nil {
				log.Fatalln(err)
			}
			fmt.Printf("分片建议\n")
			fmt.Printf("建议的分片数量:%d\n", wsInfo.Shards)
			fmt.Printf("每 24 小时可创建 Session 数:%d\n", wsInfo.SessionStartLimit.Total)
			fmt.Printf("目前还可以创建的 Session 数:%d\n", wsInfo.SessionStartLimit.Remaining)
			fmt.Printf("重置计数的剩余时间(ms):%d\n", wsInfo.SessionStartLimit.ResetAfter)
			fmt.Printf("每 5s 可以创建的 Session 数:%d\n", wsInfo.SessionStartLimit.MaxConcurrency)

			// 定义和初始化intent变量
			var intent dto.Intent = 0
			enabledHandlers := make(map[string]bool)

			//动态订阅intent
			for _, handlerName := range conf.Settings.TextIntent {
				handler, ok := getHandlerByName(handlerName)
				if !ok {
					log.Printf("Unknown handler: %s\n", handlerName)
					continue
				}
				enabledHandlers[handlerName] = true

				//多次位与 并且订阅事件
				intent |= websocket.RegisterHandlers(handler)
			}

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

			// 确保p包含conf
			p = Processor.NewProcessorV2(api, apiV2, &conf.Settings)
			Processor.SetInbound(p)

			// 启动 webhook 消息处理协程：置于 SetInbound 之后，启动窗口期事件由 messageQueue（容量 5000，路由已提前 ACK）缓冲，避免假 200 静默丢失
			go webhookHandler.ListenAndProcessMessages()

			// 早期 processor 先入 runtimeState：正向 WS 动态 wrapper 与会话 provider 按请求读取，
			// 反向 WS dial 窗口期不致拿到 nil processor；dial 完成时以最终 wsClients/processor 覆盖。
			appRuntime.Set(nil, p)

			// 同步旧库计数器到新库（阻塞），保证后续 storeIdentity 不会分配冲突的虚拟 ID
			// 计数器就绪后才连接 QQ 后端
			idmap.StartMigration()

			// 启动session manager以管理websocket连接
			// 指定需要启动的分片数为 2 的话可以手动修改 wsInfo
			if conf.Settings.ShardCount == 1 {
				go func() {
					wsInfo.Shards = uint32(conf.Settings.ShardNum)
					if wsInfo.Shards == 1 {
						if err = botgo.NewSessionManager().Start(wsInfo, token, &intent); err != nil {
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
					if err = botgo.NewSessionManager().StartSingle(wsInfoSingle, token, &intent); err != nil {
						log.Fatalln(err)
					}
				}()
				log.Printf("使用%d个分片,当前是第%d个分片,比如：[0,4]，代表分为四个片，当前链接是第 0 个片,业务稍后应该继续多开gensokyo,可在不同的服务器和ip地址 shard 为[1,4],[2,4],[3,4]的链接，才能完整接收和处理事件。\n", conf.Settings.ShardCount, conf.Settings.ShardID)
			}

		} else {
			// 设置颜色为红色
			red := color.New(color.FgRed)
			// 输出红色文本:按错误类型给出对应指引,不再笼统让用户"设置正确的token"
			red.Println(botDetailsErrorHint(meFetchErr))
		}
	}

	// 使用 gRPC（Lotus 模式）或 HTTP 处理 IDMap：置于机器人协程（session manager）启动之后，
	// Lotus 主进程模式的 grpcServer.Serve 会永久阻塞，前移会挡死 token/session 启动序列
	initLotusGrpc(conf.Settings.Lotus, conf.Settings.LotusGrpc, conf.Settings.LotusGrpcPort)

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

			// 确保所有尝试建立的连接都有对应的wsClient
			if len(wsClients) == 0 {
				log.Println("Error: Not all wsClients are initialized!(反向ws未设置或全部连接失败)")
				// 处理连接失败的情况 只启动正向
				p = Processor.NewProcessorV2(api, apiV2, &conf.Settings)
				Processor.SetInbound(p)
			} else {
				log.Println("All wsClients are successfully initialized.")
				// 所有客户端都成功初始化
				p = Processor.NewProcessor(api, apiV2, &conf.Settings, wsClients)
				Processor.SetInbound(p)
			}
		} else {
			// p一定需要初始化
			p = Processor.NewProcessorV2(api, apiV2, &conf.Settings)
			Processor.SetInbound(p)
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
		appRuntime.Set(wsClients, p)
	}

	// // 启动一个用于 pprof 的 HTTP 服务器
	// go func() {
	// 	log.Println("pprof server running on :6060")
	// 	if err := http.ListenAndServe("localhost:6060", nil); err != nil {
	// 		log.Fatalf("pprof server failed: %s", err)
	// 	}
	// }()

	//杂七杂八的地方
	if conf.Settings.MemoryMsgid {
		echo.StartCleanupRoutine()
	}
	idmap.StartUsernameCacheCleanup()

	// 反向 WS dial：webui/HTTP 已就绪，dial 重试不再阻塞 webui；完成后会话页渐现。
	if conf.Settings.AppID != 12345 && meFetchErr == nil {
		dialReverseWs()
	}

	// 使用通道来等待信号
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	// 阻塞主线程，直到接收到信号
	<-sigCh

	// 关闭 WebSocket 连接（读 runtimeState 快照：dial 在启动后才完成）
	for _, client := range appRuntime.WsClients() {
		err := client.Close()
		if err != nil {
			log.Printf("Error closing WebSocket connection: %v\n", err)
		}
	}

	// 停止内存清理线程
	if conf.Settings.MemoryMsgid {
		echo.StopCleanupRoutine()
	}

	// 关闭BoltDB数据库
	url.CloseDB()
	idmap.CloseDB()

	// 在关闭WebSocket客户端之前（读 runtimeState 快照）
	if proc := appRuntime.Processor(); proc != nil {
		for _, wsClient := range proc.WsServerClientsSnapshot() {
			if err := wsClient.Close(); err != nil {
				log.Printf("Error closing WebSocket server client: %v\n", err)
			}
		}
	}

	// 使用一个5秒的超时优雅地关闭Gin服务器
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		log.Fatal("Server forced to shutdown:", err)
	}
}

// runtimeState 守护 apiv1/apiv2、反向 WS 客户端与 processor 的跨 goroutine 读写（架构契约 §5）：
// Set 写锁、读快照读锁。启动期先入早期 processor，dial 完成时以最终状态覆盖；
// apiv1/apiv2 于创建成功后经 SetApi 发布——webui/httpapi/上传/正向 WS 的引擎注册
// 先于创建（首屏 GUI 保障），按请求经 Api()/ApiV2() 懒读快照。
type runtimeState struct {
	mu        sync.RWMutex
	api       openapi.OpenAPI
	apiV2     openapi.OpenAPI
	wsClients []*wsclient.WebSocketClient
	processor *Processor.Processors
}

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

// WsClients 返回反向 WS 客户端列表的快照副本。
func (s *runtimeState) WsClients() []*wsclient.WebSocketClient {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*wsclient.WebSocketClient, len(s.wsClients))
	copy(out, s.wsClients)
	return out
}

// Processor 返回当前 processor（未注入时为 nil）。
func (s *runtimeState) Processor() *Processor.Processors {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.processor
}

// appRuntime 是 runtimeState 的全局实例：main 启动序列 / 会话 provider / 正向 WS 动态
// wrapper / 关闭路径共用。
var appRuntime = &runtimeState{}

// webuiSessionProvider 聚合反向 WS（runtimeState.wsClients，dial 完成后静态）与正向 WS
// （processor.WsServerClients，随连接动态增删）会话，供 WebUI 会话页只读展示与断开。
type webuiSessionProvider struct {
	state *runtimeState
}

// forwardSessionID 正向 WS 会话 ID："fws-" + sha256(remoteAddr) 前 16 hex。
func forwardSessionID(remoteAddr string) string {
	sum := sha256.Sum256([]byte(remoteAddr))
	return "fws-" + hex.EncodeToString(sum[:])[:16]
}

func (sp *webuiSessionProvider) Sessions() []webui.SessionView {
	views := make([]webui.SessionView, 0)
	for _, wc := range sp.state.WsClients() {
		info := wc.SessionView()
		views = append(views, webui.SessionView{
			ID:           info.ID,
			Kind:         "reverse_ws",
			Endpoint:     info.Endpoint,
			BotID:        info.BotID,
			Connected:    info.Connected,
			Reconnecting: info.Reconnecting,
		})
	}
	proc := sp.state.Processor()
	if proc == nil {
		return views
	}
	for _, sc := range proc.WsServerClientsSnapshot() {
		wsc, ok := sc.(*server.WebSocketServerClient)
		if !ok || wsc.Conn == nil {
			continue
		}
		// 在列表即 connected：断开时 wsHandler defer 自动移除
		addr := wsc.Conn.RemoteAddr().String()
		views = append(views, webui.SessionView{
			ID:         forwardSessionID(addr),
			Kind:       "forward_ws",
			RemoteAddr: addr,
			Connected:  true,
		})
	}
	return views
}

func (sp *webuiSessionProvider) Kill(id string) bool {
	for _, wc := range sp.state.WsClients() {
		if wc.SessionView().ID == id {
			// Close 幂等；断开后 closed 守卫阻止自动重连，需重启进程恢复
			return wc.Close() == nil
		}
	}
	proc := sp.state.Processor()
	if proc == nil {
		return false
	}
	for _, sc := range proc.WsServerClientsSnapshot() {
		wsc, ok := sc.(*server.WebSocketServerClient)
		if !ok || wsc.Conn == nil {
			continue
		}
		if forwardSessionID(wsc.Conn.RemoteAddr().String()) == id {
			return sc.Close() == nil
		}
	}
	return false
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
	if err := configbootstrap.MigrateFile("config.yml"); err != nil {
		return err
	}
	return config.CreateAndWriteConfigTemp()
}

func setupConfigWatcher(configFilePath string) {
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

	// Start the goroutine to handle file system events.
	go func() {
		defer mylog.RecoverPanic("config.watcher")
		for {
			select {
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
	c.String(http.StatusOK, output)
}

// HealthzHandler 健康检查端点，用于 K8s 探活和负载均衡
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
