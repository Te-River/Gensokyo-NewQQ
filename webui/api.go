package webui

import (
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/config"
	configbootstrap "github.com/hoshinonyaruko/gensokyo/internal/infrastructure/config"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/openapi"
)

//go:embed dist/*
//go:embed dist/css/*
//go:embed dist/fonts/*
//go:embed dist/icons/*
//go:embed dist/js/*
var content embed.FS

// configFilePath 是配置文件路径的单一真源：由 main 启动时经 SetConfigPath 注入，
// 与主进程读取配置的路径同源；默认 CWD 相对 config.yml。
var configFilePath = "config.yml"

// SetConfigPath 注入配置路径单一真源，启动时在服务可用前调用一次。
func SetConfigPath(path string) { configFilePath = path }

var (
	shutdownMu   sync.RWMutex
	shutdownFunc func(reason string)
)

// SetShutdownFunc 注入优雅关闭钩子（main 启动时调用一次）；WebUI 退出端点只调用它，不再直接 os.Exit。
func SetShutdownFunc(fn func(string)) {
	shutdownMu.Lock()
	shutdownFunc = fn
	shutdownMu.Unlock()
}

// RequestShutdown 触发已注入的关闭钩子；未注入时返回 false（由调用方回 503）。
// 钩子须自行异步执行关闭流程、立即返回，避免阻塞当前 HTTP 响应。
func RequestShutdown(reason string) bool {
	shutdownMu.RLock()
	fn := shutdownFunc
	shutdownMu.RUnlock()
	if fn == nil {
		return false
	}
	fn(reason)
	return true
}

// CombinedMiddleware 创建并返回带有依赖的中间件闭包；apiV2 经 getter 按请求懒读——
// 引擎注册先于 apiv2 创建（首屏 GUI 保障），未就绪时 getter 返回 nil → messages 端点 503。
func CombinedMiddleware(apiV2Fn func() openapi.OpenAPI) gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/webui/api") {
			// 处理API请求：请求体上限 → 同源校验 → Cookie 鉴权 → CSRF
			if !webuiAPIGuard(c) {
				return
			}
			appIDStr := config.GetAppIDStr()
			//todo 完善logs的 get方法 来获取历史日志
			// 检查路径是否匹配 `/api/{uin}/process/logs`（WS 升级路径已在守卫内完成 Origin 同源校验）
			if strings.HasPrefix(c.Param("filepath"), "/api/") && strings.HasSuffix(c.Param("filepath"), "/process/logs") {
				if c.GetHeader("Upgrade") == "websocket" {
					mylog.WsHandlerWithDependencies(c)
				} else {
					getProcessLogs(c)
				}
				return
			}
			//主页日志
			if c.Param("filepath") == "/api/logs" {
				if c.GetHeader("Upgrade") == "websocket" {
					mylog.WsHandlerWithDependencies(c)
				} else {
					getProcessLogs(c)
				}
				return
			}
			// 设备连接矩阵（真实配置状态）
			if c.Param("filepath") == "/api/"+appIDStr+"/devices" && c.Request.Method == http.MethodGet {
				HandleDevicesRequest(c)
				return
			}
			// 会话列表（反向/正向 WS）
			if c.Param("filepath") == "/api/"+appIDStr+"/sessions" && c.Request.Method == http.MethodGet {
				HandleSessionsRequest(c)
				return
			}
			// 断开会话；反向 WS 断开后暂停自动重连
			if strings.HasPrefix(c.Param("filepath"), "/api/"+appIDStr+"/sessions/") && c.Request.Method == http.MethodDelete {
				HandleSessionDelete(c, strings.TrimPrefix(c.Param("filepath"), "/api/"+appIDStr+"/sessions/"))
				return
			}
			// 重新连接反向 WS 会话
			if strings.HasPrefix(c.Param("filepath"), "/api/"+appIDStr+"/sessions/") &&
				strings.HasSuffix(c.Param("filepath"), "/reconnect") && c.Request.Method == http.MethodPost {
				id := strings.TrimSuffix(strings.TrimPrefix(c.Param("filepath"), "/api/"+appIDStr+"/sessions/"), "/reconnect")
				HandleSessionReconnect(c, id)
				return
			}
			// 注销当前会话（撤销当前登录 cookie）
			if c.Param("filepath") == "/api/logout" && c.Request.Method == http.MethodPost {
				HandleLogoutRequest(c)
				return
			}
			// 撤销全部登录 cookie 并轮换 CSRF token
			if c.Param("filepath") == "/api/sessions/revoke-all" && c.Request.Method == http.MethodPost {
				HandleRevokeAllSessions(c)
				return
			}
			// 管理操作审计（只读）
			if c.Param("filepath") == "/api/"+appIDStr+"/audit" && c.Request.Method == http.MethodGet {
				HandleAuditRequest(c)
				return
			}
			// 数据页：idmap/echo/botstats 只读浏览（架构契约 §4.2-4.4）
			if c.Param("filepath") == "/api/"+appIDStr+"/data/idmap" && c.Request.Method == http.MethodGet {
				HandleDataIdmap(c)
				return
			}
			if c.Param("filepath") == "/api/"+appIDStr+"/data/echo" && c.Request.Method == http.MethodGet {
				HandleDataEcho(c)
				return
			}
			if c.Param("filepath") == "/api/"+appIDStr+"/data/botstats" && c.Request.Method == http.MethodGet {
				HandleDataBotstats(c)
				return
			}
			// 消息台联系人下拉/侧边栏（idmap 只读）
			if c.Param("filepath") == "/api/"+appIDStr+"/contacts" && c.Request.Method == http.MethodGet {
				HandleContacts(c)
				return
			}
			// 发送消息（纯文本主动发送；apiV2 经 getter 按请求懒读，未就绪回 503）
			if c.Param("filepath") == "/api/"+appIDStr+"/messages" && c.Request.Method == http.MethodPost {
				HandleMessagesRequest(c, apiV2Fn())
				return
			}
			// 消息台会话历史（只读；ts 升序）
			if c.Param("filepath") == "/api/"+appIDStr+"/messages/history" && c.Request.Method == http.MethodGet {
				HandleMessageHistory(c)
				return
			}
			//获取机器人列表
			if c.Param("filepath") == "/api/accounts" {
				HandleAccountsRequest(c)
				return
			}
			//获取当前选中机器人的配置
			if c.Param("filepath") == "/api/"+appIDStr+"/config" && c.Request.Method == http.MethodGet {
				AccountConfigReadHandler(c)
				return
			}
			// 配置备份列表 / 创建备份
			if c.Param("filepath") == "/api/"+appIDStr+"/config/backups" {
				switch c.Request.Method {
				case http.MethodGet:
					HandleConfigBackupsList(c)
				case http.MethodPost:
					HandleConfigBackupCreate(c)
				default:
					c.Status(http.StatusMethodNotAllowed)
				}
				return
			}
			// 从备份恢复配置（恢复前校验 + 备份当前）
			if c.Param("filepath") == "/api/"+appIDStr+"/config/restore" && c.Request.Method == http.MethodPost {
				HandleConfigRestore(c)
				return
			}
			// 配置差异预览（只读，不写盘）
			if c.Param("filepath") == "/api/"+appIDStr+"/config/preview" && c.Request.Method == http.MethodPost {
				HandleConfigPreview(c)
				return
			}
			//删除当前选中机器人的配置并生成新的配置
			if c.Param("filepath") == "/api/"+appIDStr+"/config" && c.Request.Method == http.MethodDelete {
				handleDeleteConfig(c)
				return
			}
			//结束当前实例的进程（委托给 main 注入的优雅关闭钩子）
			if c.Param("filepath") == "/api/"+appIDStr+"/process" && c.Request.Method == http.MethodDelete {
				ip := c.ClientIP()
				if RequestShutdown("webui") {
					Audit(ip, "shutdown_request", "process", "ok")
					c.JSON(http.StatusAccepted, gin.H{"code": 0, "message": "shutdown initiated"})
				} else {
					Audit(ip, "shutdown_request", "process", "hook not configured")
					c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "message": "shutdown hook not configured"})
				}
				return
			}
			//进程监控
			if c.Param("filepath") == "/api/status" && c.Request.Method == http.MethodGet {
				// 检查操作系统是否不为Android
				if runtime.GOOS != "android" {
					handleSysInfo(c)
				}
				return
			}
			//更新当前选中机器人的配置并重启应用(保持地址不变)
			if c.Param("filepath") == "/api/"+appIDStr+"/config" && c.Request.Method == http.MethodPatch {
				handlePatchConfig(c)
				return
			}
			// 处理/api/login的POST请求
			if c.Param("filepath") == "/api/login" && c.Request.Method == http.MethodPost {
				HandleLoginRequest(c)
				return
			}
			// 处理/api/check-login-status的GET请求
			if c.Param("filepath") == "/api/check-login-status" && c.Request.Method == http.MethodGet {
				HandleCheckLoginStatusRequest(c)
				return
			}
			// 如果还有其他API端点，可以在这里继续添加...
		} else {
			// 否则，处理静态文件请求
			// 如果请求是 "/webui/" ，默认为 "index.html"
			filepathRequested := c.Param("filepath")
			if filepathRequested == "" || filepathRequested == "/" {
				filepathRequested = "index.html"
			}

			// 路径穿越防护：拒绝 ..、反斜杠、NUL，并用 path.Clean 规整相对路径
			filepathRequested = strings.TrimPrefix(filepathRequested, "/")
			if strings.Contains(filepathRequested, "..") ||
				strings.ContainsAny(filepathRequested, "\\\x00") {
				c.Status(http.StatusBadRequest)
				return
			}
			filepathRequested = strings.TrimPrefix(path.Clean("/"+filepathRequested), "/")
			if filepathRequested == "" || filepathRequested == "." {
				c.Status(http.StatusNotFound)
				return
			}

			// 使用 embed.FS 读取文件内容
			data, err := content.ReadFile("dist/" + filepathRequested)
			if err != nil {
				fmt.Println("Error reading file:", err)
				c.Status(http.StatusNotFound)
				return
			}

			mimeType := getContentType(filepathRequested)

			c.Data(http.StatusOK, mimeType, data)
		}
		// 调用c.Next()以继续处理请求链
		c.Next()
	}
}

// SendMessageRequest 定义了发送消息请求的数据结构
type SendMessageRequest struct {
	Message string `json:"message"`
	ID      string `json:"id"`
}

func getContentType(path string) string {
	switch filepath.Ext(path) {
	case ".html":
		return "text/html"
	case ".js":
		return "application/javascript"
	case ".css":
		return "text/css"
	case ".json":
		return "application/json"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	default:
		return "text/plain"
	}
}

func HandleAccountsRequest(c *gin.Context) {
	responseData := []gin.H{
		{
			"uin":             config.GetAppID(),
			"predefined":      false,
			"process_created": true,
		},
	}

	c.JSON(http.StatusOK, responseData)
}

// 待完善 从mylog通道取出日志信息,然后一股脑返回
func getProcessLogs(c *gin.Context) {
	c.JSON(200, []interface{}{})
}

// AccountConfigReadHandler 是用来处理读取配置文件的HTTP请求的
func AccountConfigReadHandler(c *gin.Context) {
	// 读取config.yml文件（单一真源路径，与主进程读取同源）
	yamlFile, err := os.ReadFile(configFilePath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Unable to read config file"})
		return
	}

	// 创建JSON响应
	jsonResponse := gin.H{
		"content": string(yamlFile),
	}

	// 将JSON响应发送回客户端
	c.JSON(http.StatusOK, jsonResponse)
}

// 删除配置的处理函数
func handleDeleteConfig(c *gin.Context) {
	ip := c.ClientIP()
	// 这里调用删除配置的函数
	err := config.DeleteConfig() // 假设DeleteConfig接受文件路径作为参数
	if err != nil {
		Audit(ip, "config_delete", "config", "error")
		// 如果删除出现错误，返回服务器错误状态码
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	Audit(ip, "config_delete", "config", "ok")
	// 删除成功，返回204 No Content状态码
	c.Status(http.StatusNoContent)
}

// handlePatchConfig 用来处理PATCH请求，更新config.yml文件的内容：
// 解析 → 版本低于当前时沿版本链迁移（旧格式内容同样转为新版）→ Validate 校验 → 原子写入。
// 版本不匹配或内容损坏回 400 且不写盘；磁盘写入失败回 500。
func handlePatchConfig(c *gin.Context) {
	ip := c.ClientIP()
	// 解析请求体中的JSON数据
	var jsonBody struct {
		Content string `json:"content"`
	}
	if err := c.BindJSON(&jsonBody); err != nil {
		if isBodyTooLarge(err) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			return
		}
		Audit(ip, "config_save", "config", "invalid body")
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	// 写入 main 注入的单一真源路径：保证「网页保存的 = 主进程读的」
	// （旧实现写 exe 目录下的 config.yml，与主进程按 CWD 相对路径读取不一致）

	// 解析 + 迁移 + 校验 + 原子写；任一步失败均不改动配置文件
	if err := configbootstrap.SaveConfigContent(configFilePath, []byte(jsonBody.Content)); err != nil {
		status := http.StatusBadRequest
		var ce *configbootstrap.Error
		if errors.As(err, &ce) && ce.Kind == configbootstrap.KindIO {
			status = http.StatusInternalServerError
		}
		Audit(ip, "config_save", "config", "error")
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}

	Audit(ip, "config_save", "config", "ok")
	// 如果没有错误，返回成功响应
	c.JSON(http.StatusOK, gin.H{"message": "Config updated successfully"})
}

// HandleLoginRequest处理登录请求
func HandleLoginRequest(c *gin.Context) {
	var json struct {
		Username string `json:"username" binding:"required"`
		Password string `json:"password" binding:"required"`
	}

	if err := c.ShouldBindJSON(&json); err != nil {
		if isBodyTooLarge(err) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 输入长度上限：避免超长用户名/密码进入日志、审计或常量时间哈希
	if len(json.Username) > 64 || len(json.Password) > 256 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid credentials length"})
		return
	}

	ip := c.ClientIP()
	maskedUser := maskLoginName(json.Username)
	if retryAfter, blocked := loginFailureLimiter.RetryAfter(ip); blocked {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
		Audit(ip, "login_rate_limited", maskedUser, "blocked")
		mylog.Printf("webui: login rate limited ip=%s user=%s", ip, maskedUser)
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many login attempts"})
		return
	}

	if !checkCredentials(json.Username, json.Password) {
		loginFailureLimiter.RecordFailure(ip)
		Audit(ip, "login_failed", maskedUser, "invalid credentials")
		mylog.Printf("webui: login failed ip=%s user=%s", ip, maskedUser)
		c.JSON(http.StatusUnauthorized, gin.H{"isLoggedIn": false})
		return
	}
	loginFailureLimiter.Reset(ip)

	// 令牌与 cookie 都生成成功后再下发，避免失败路径留下半套凭据
	csrfToken, err := generateCSRFToken()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate csrf token"})
		return
	}
	cookieValue, err := GenerateCookie()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate cookie"})
		return
	}
	setAuthCookie(c, loginCookieName, cookieValue, true)
	setAuthCookie(c, csrfCookieName, csrfToken, false)

	Audit(ip, "login_success", maskedUser, "ok")
	mylog.Printf("webui: login success ip=%s user=%s", ip, maskedUser)

	// 响应体不再回传 cookie 值，浏览器依赖 Set-Cookie 落盘
	c.JSON(http.StatusOK, gin.H{
		"isLoggedIn": true,
	})
}

func checkCredentials(username, password string) bool {
	serverUsername := config.GetServerUserName()
	serverPassword := config.GetServerUserPassword()

	// 先哈希到定长再常量时间比较，避免长度差异泄漏
	userSum := sha256.Sum256([]byte(username))
	expectedUser := sha256.Sum256([]byte(serverUsername))
	passSum := sha256.Sum256([]byte(password))
	expectedPass := sha256.Sum256([]byte(serverPassword))
	userOK := subtle.ConstantTimeCompare(userSum[:], expectedUser[:])
	passOK := subtle.ConstantTimeCompare(passSum[:], expectedPass[:])
	return userOK&passOK == 1
}

// HandleCheckLoginStatusRequest 检查登录状态的处理函数
func HandleCheckLoginStatusRequest(c *gin.Context) {
	// 从请求中获取cookie
	cookieValue, err := c.Cookie("login_cookie")
	if err != nil {
		// 如果cookie不存在，而不是返回BadRequest(400)，我们返回一个OK(200)的响应
		c.JSON(http.StatusOK, gin.H{"isLoggedIn": false, "error": "Cookie not provided"})
		return
	}

	// 使用ValidateCookie函数验证cookie
	isValid, err := ValidateCookie(cookieValue)
	if err != nil {
		switch err {
		case ErrCookieNotFound:
			c.JSON(http.StatusOK, gin.H{"isLoggedIn": false, "error": "Cookie not found"})
		case ErrCookieExpired:
			c.JSON(http.StatusOK, gin.H{"isLoggedIn": false, "error": "Cookie has expired"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"isLoggedIn": false, "error": "Internal server error"})
		}
		return
	}

	if isValid {
		// 已登录但缺 csrf_token cookie（存量会话）时补发，后续非 GET 请求才可通过 CSRF 校验
		if err := ensureCSRFCookie(c); err != nil {
			mylog.Printf("webui: ensure csrf token failed: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"isLoggedIn": false, "error": "Internal server error"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"isLoggedIn": true})
	} else {
		c.JSON(http.StatusOK, gin.H{"isLoggedIn": false, "error": "Invalid cookie"})
	}
}
