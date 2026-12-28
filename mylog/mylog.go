package mylog

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fatih/color"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/hoshinonyaruko/gensokyo/config"
)

type LogLevel int

const (
	LogLevelDebug LogLevel = iota
	LogLevelInfo
	LogLevelWarn
	LogLevelError
)

var currentLevel = LogLevelInfo // 默认日志级别为 INFO

type Client struct {
	conn      *websocket.Conn
	send      chan EnhancedLogEntry
	done      chan struct{}
	closeOnce sync.Once
}

type MyLogAdapter struct {
	Level         LogLevel
	EnableFileLog bool
	FileLogPath   string
}

func GetLogLevelFromConfig(logLevel int) LogLevel {
	switch logLevel {
	case 0:
		return LogLevelDebug
	case 1:
		return LogLevelInfo
	case 2:
		return LogLevelWarn
	case 3:
		return LogLevelError
	default:
		return LogLevelInfo // 默认为 Info
	}
}

var logPath string
var logMutex sync.Mutex
var StartTime = time.Now()

// 全局指标计数器
var (
	MetricMsgReceived uint64
	MetricMsgSent     uint64
	MetricErrorCount  uint64
	MetricSlowEvents  uint64
)

func IncrementMsgReceived() {
	atomic.AddUint64(&MetricMsgReceived, 1)
}

func IncrementMsgSent() {
	atomic.AddUint64(&MetricMsgSent, 1)
}

func IncrementErrorCount() {
	atomic.AddUint64(&MetricErrorCount, 1)
}

func IncrementSlowEvents() {
	atomic.AddUint64(&MetricSlowEvents, 1)
}

var (
	colorBlue   = color.New(color.FgBlue).SprintFunc()
	colorGreen  = color.New(color.FgGreen).SprintFunc()
	colorYellow = color.New(color.FgYellow).SprintFunc()
	colorRed    = color.New(color.FgRed).SprintFunc()
	colorFatal  = color.New(color.FgRed, color.Bold).SprintFunc()
)

func init() {
	exePath, err := os.Executable()
	if err != nil {
		panic(err)
	}

	exeDir := filepath.Dir(exePath)
	logPath = filepath.Join(exeDir, "log")
}

// 全局变量，用于存储日志启用状态
var enableFileLogGlobal bool

// SetEnableFileLog 设置 enableFileLogGlobal 的值
func SetEnableFileLog(value bool) {
	enableFileLogGlobal = value
}

// 接收新参数，并设置文件日志路径
func NewMyLogAdapter(level LogLevel, enableFileLog bool) *MyLogAdapter {
	SetEnableFileLog(enableFileLog)
	if enableFileLog {
		if _, err := os.Stat(logPath); os.IsNotExist(err) {
			err := os.MkdirAll(logPath, 0755)
			if err != nil {
				panic(err)
			}
		}
	}

	return &MyLogAdapter{
		Level:         level,
		EnableFileLog: enableFileLog,
		FileLogPath:   logPath,
	}
}

func getCurrentLogFilename() string {
	suffixMins := config.GetLogSuffixPerMins()
	now := time.Now().UTC()
	if suffixMins <= 0 {
		dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		return "gensokyo-" + dayStart.Format("2006-01-02T15-04Z") + ".log"
	}

	currentMinutes := now.Hour()*60 + now.Minute()
	windowStartMinutes := (currentMinutes / suffixMins) * suffixMins
	windowStartHour := windowStartMinutes / 60
	windowStartMinute := windowStartMinutes % 60
	windowStart := time.Date(now.Year(), now.Month(), now.Day(), windowStartHour, windowStartMinute, 0, 0, time.UTC)

	return "gensokyo-" + windowStart.Format("2006-01-02T15-04Z") + ".log"
}

func writeLogToFile(baseDir string, level string, message string) {
	if baseDir == "" {
		return
	}
	logMutex.Lock()
	defer logMutex.Unlock()

	if err := os.MkdirAll(baseDir, 0755); err != nil {
		fmt.Println("Error creating log directory:", err)
		return
	}

	logEntry := formatLogLine(level, message) + "\n"
	filePath := filepath.Join(baseDir, getCurrentLogFilename())
	rotateLogFileIfNeeded(filePath, int64(len(logEntry)))

	file, err := os.OpenFile(filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		fmt.Println("Error opening log file:", err)
		return
	}

	if _, err := file.WriteString(logEntry); err != nil {
		_ = file.Close()
		fmt.Println("Error writing to log file:", err)
		return
	}
	if err := file.Close(); err != nil {
		fmt.Println("Error closing log file:", err)
		return
	}
	cleanupLogFiles(baseDir, filePath)
}

func rotateLogFileIfNeeded(filePath string, incomingBytes int64) {
	maxBytes := int64(config.GetLogMaxSizeMB()) * 1024 * 1024
	if maxBytes <= 0 {
		return
	}

	info, err := os.Stat(filePath)
	if err != nil {
		return
	}
	if info.Size()+incomingBytes <= maxBytes {
		return
	}

	ext := filepath.Ext(filePath)
	base := strings.TrimSuffix(filePath, ext)
	utcStamp := time.Now().UTC().Format("2006-01-02T15-04-05.000Z")
	for i := 0; ; i++ {
		rotatedPath := fmt.Sprintf("%s.%s%s", base, utcStamp, ext)
		if i > 0 {
			rotatedPath = fmt.Sprintf("%s.%s.%d%s", base, utcStamp, i, ext)
		}
		if _, err := os.Stat(rotatedPath); os.IsNotExist(err) {
			if err := os.Rename(filePath, rotatedPath); err != nil {
				fmt.Println("Error rotating log file:", err)
			}
			return
		}
	}
}

type logFileCandidate struct {
	path    string
	modTime time.Time
}

func cleanupLogFiles(baseDir, currentFilePath string) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return
	}

	currentAbs, err := filepath.Abs(currentFilePath)
	if err != nil {
		currentAbs = currentFilePath
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -config.GetLogMaxAgeDays())
	oldFiles := make([]logFileCandidate, 0, len(entries))

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".log" {
			continue
		}

		path := filepath.Join(baseDir, entry.Name())
		absPath, err := filepath.Abs(path)
		if err != nil {
			absPath = path
		}
		if absPath == currentAbs {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().UTC().Before(cutoff) {
			_ = os.Remove(path)
			continue
		}

		oldFiles = append(oldFiles, logFileCandidate{path: path, modTime: info.ModTime()})
	}

	sort.Slice(oldFiles, func(i, j int) bool {
		return oldFiles[i].modTime.After(oldFiles[j].modTime)
	})

	keepFiles := config.GetLogKeepFiles()
	for i := keepFiles; i < len(oldFiles); i++ {
		_ = os.Remove(oldFiles[i].path)
	}
}

// 文件日志记录函数
func (adapter *MyLogAdapter) logToFile(level, message string) {
	if !adapter.EnableFileLog {
		return
	}
	writeLogToFile(adapter.FileLogPath, level, message)
}

// 独立的文件日志记录函数
func LogToFile(level, message string) {
	if !enableFileLogGlobal {
		return
	}
	writeLogToFile(logPath, level, message)
}

func printConsole(level string, message string) {
	timestamp, levelText, module, body := formatLogParts(level, message)
	if config.GetLogColorEnabled() {
		var coloredLevel interface{}
		switch level {
		case "TRACE":
			coloredLevel = colorBlue(levelText)
		case "DEBUG":
			coloredLevel = colorBlue(levelText)
		case "INFO":
			coloredLevel = colorGreen(levelText)
		case "WARN":
			coloredLevel = colorYellow(levelText)
		case "ERROR":
			coloredLevel = colorRed(levelText)
		case "FATAL":
			coloredLevel = colorFatal(levelText)
		default:
			coloredLevel = levelText
		}
		fmt.Printf("%s %s [%s] %s\n", timestamp, coloredLevel, module, body)
	} else {
		fmt.Println(formatLogLine(level, message))
	}
}

func formatLogLine(level, message string) string {
	timestamp, levelText, module, body := formatLogParts(level, message)
	return fmt.Sprintf("%s %s [%s] %s", timestamp, levelText, module, body)
}

func formatLogParts(level, message string) (string, string, string, string) {
	now := time.Now()
	timestamp := strings.ToUpper(now.Format("2006/Jan/02 PM 03:04:05"))
	module, body := extractModule(strings.TrimSpace(message))
	return timestamp, fmt.Sprintf("[%-5s]", strings.ToUpper(level)), module, body
}

func extractModule(message string) (string, string) {
	const defaultModule = "core"
	if !strings.HasPrefix(message, "[") {
		return defaultModule, message
	}
	end := strings.Index(message, "]")
	if end <= 1 || end > 32 {
		return defaultModule, message
	}
	module := strings.TrimSpace(message[1:end])
	if module == "" || strings.ContainsAny(module, " \t\r\n") {
		return defaultModule, message
	}
	return strings.ToLower(module), strings.TrimSpace(message[end+1:])
}

// Debug logs a message at the debug level.
func (adapter *MyLogAdapter) Debug(v ...interface{}) {
	if adapter.Level <= LogLevelDebug {
		message := fmt.Sprint(v...)
		printConsole("DEBUG", message)
		adapter.logToFile("DEBUG", message)
		emitLog("DEBUG", message)
	}
}

// Info logs a message at the info level.
func (adapter *MyLogAdapter) Info(v ...interface{}) {
	if adapter.Level <= LogLevelInfo {
		message := fmt.Sprint(v...)
		printConsole("INFO", message)
		adapter.logToFile("INFO", message)
		emitLog("INFO", message)
	}
}

// Warn logs a message at the warn level.
func (adapter *MyLogAdapter) Warn(v ...interface{}) {
	if adapter.Level <= LogLevelWarn {
		message := fmt.Sprint(v...)
		printConsole("WARN", message)
		adapter.logToFile("WARN", message)
		emitLog("WARN", message)
	}
}

// Error logs a message at the error level.
func (adapter *MyLogAdapter) Error(v ...interface{}) {
	if adapter.Level <= LogLevelError {
		message := fmt.Sprint(v...)
		printConsole("ERROR", message)
		adapter.logToFile("ERROR", message)
		emitLog("ERROR", message)
	}
}

// Debugf logs a formatted message at the debug level.
func (adapter *MyLogAdapter) Debugf(format string, v ...interface{}) {
	if adapter.Level <= LogLevelDebug {
		message := fmt.Sprintf(format, v...)
		printConsole("DEBUG", message)
		adapter.logToFile("DEBUG", message)
		emitLog("DEBUG", message)
	}
}

// Infof logs a formatted message at the info level.
func (adapter *MyLogAdapter) Infof(format string, v ...interface{}) {
	if adapter.Level <= LogLevelInfo {
		message := fmt.Sprintf(format, v...)
		printConsole("INFO", message)
		adapter.logToFile("INFO", message)
		emitLog("INFO", message)
	}
}

// Warnf logs a formatted message at the warn level.
func (adapter *MyLogAdapter) Warnf(format string, v ...interface{}) {
	if adapter.Level <= LogLevelWarn {
		message := fmt.Sprintf(format, v...)
		printConsole("WARN", message)
		adapter.logToFile("WARN", message)
		emitLog("WARN", message)
	}
}

// Errorf logs a formatted message at the error level.
func (adapter *MyLogAdapter) Errorf(format string, v ...interface{}) {
	if adapter.Level <= LogLevelError {
		message := fmt.Sprintf(format, v...)
		printConsole("ERROR", message)
		adapter.logToFile("ERROR", message)
		emitLog("ERROR", message)
	}
}

// Sync 实现 Botgo SDK 的 Sync 方法
func (adapter *MyLogAdapter) Sync() error {
	return nil
}

// 全局 WebSocket 客户端集合
var wsClients = make(map[*Client]bool)
var lock = sync.RWMutex{}
var broadcasterOnce sync.Once

type EnhancedLogEntry struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

// 日志频道，所有的 WebSocket 客户端都会在此监听日志事件
var logChannel = make(chan EnhancedLogEntry, 1000)

func SetLogLevel(level LogLevel) {
	if level >= LogLevelDebug && level <= LogLevelError {
		currentLevel = level
	} else {
		log.Printf("Invalid log level: %d", level)
	}
}

func Println(v ...interface{}) {
	if currentLevel <= LogLevelInfo {
		message := fmt.Sprint(v...)
		printConsole("INFO", message)
		emitLog("INFO", message)
		LogToFile("INFO", message)
	}
}

func Printf(format string, v ...interface{}) {
	if currentLevel <= LogLevelInfo {
		message := fmt.Sprintf(format, v...)
		printConsole("INFO", message)
		emitLog("INFO", message)
		LogToFile("INFO", message)
	}
}

func Warnf(format string, v ...interface{}) {
	if currentLevel <= LogLevelWarn {
		message := fmt.Sprintf(format, v...)
		printConsole("WARN", message)
		emitLog("WARN", message)
		LogToFile("WARN", message)
	}
}

func Errorf(format string, v ...interface{}) {
	if currentLevel <= LogLevelError {
		message := fmt.Sprintf(format, v...)
		printConsole("ERROR", message)
		emitLog("ERROR", message)
		LogToFile("ERROR", message)
	}
}

func Fatalf(format string, v ...interface{}) {
	message := fmt.Sprintf(format, v...)
	printConsole("FATAL", message)
	emitLog("FATAL", message)
	LogToFile("FATAL", message)
	os.Exit(1)
}

func emitLog(level, message string) {
	entry := EnhancedLogEntry{
		Time:    strings.ToUpper(time.Now().Format("2006/Jan/02 PM 03:04:05")),
		Level:   level,
		Message: message,
	}
	// 非阻塞发送，如果通道满了就尝试备份日志。
	select {
	case logChannel <- entry:
		// 日志成功发送到通道。
	default:
		// 通道满了，备份日志到文件或数据库。
		//backupLog(entry)
	}
}

// 返回日志通道，以便我们的 WebSocket 服务端可以监听和广播日志事件
func LogChannel() chan EnhancedLogEntry {
	return logChannel
}

var upgrader = websocket.Upgrader{
	CheckOrigin: checkLogOrigin,
}

// checkLogOrigin 只放行空 Origin（非浏览器客户端）与同源 Origin，跨源拒绝升级。
func checkLogOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		fmt.Printf("拒绝非法 Origin 的日志 websocket 连接: host=%s\n", r.Host)
		return false
	}
	if !strings.EqualFold(u.Host, r.Host) {
		fmt.Printf("拒绝跨源日志 websocket 连接: origin=%s host=%s\n", u.Host, r.Host)
		return false
	}
	return true
}

// startLogBroadcaster 进程内只启动一个广播协程，把 logChannel 的日志扇出给所有已注册客户端。
func startLogBroadcaster() {
	broadcasterOnce.Do(func() {
		go func() {
			for logEntry := range logChannel {
				lock.RLock()
				for client := range wsClients {
					// 非阻塞写入：慢客户端的 send 队列满了直接丢帧
					select {
					case client.send <- logEntry:
					default:
					}
				}
				lock.RUnlock()
			}
		}()
	})
}

func WsHandlerWithDependencies(c *gin.Context) {
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		fmt.Println("无法升级为websocket:", err)
		return
	}

	client := &Client{conn: ws, send: make(chan EnhancedLogEntry, 256), done: make(chan struct{})}

	lock.Lock()
	wsClients[client] = true
	lock.Unlock()
	startLogBroadcaster()

	// 输出新的 WebSocket 客户端连接信息
	fmt.Println("新的webui用户已连接!")

	var pumps sync.WaitGroup
	pumps.Add(2)
	go func() {
		defer pumps.Done()
		client.writePump()
	}()
	go func() {
		defer pumps.Done()
		client.readPump()
	}()

	// 连接结束时两个泵均已退出，handler 返回（不再持有任何日志消费循环）
	<-client.done
	pumps.Wait()
}

// close 幂等关闭客户端：移出广播集合、关闭连接并唤醒等待方
func (c *Client) close() {
	c.closeOnce.Do(func() {
		lock.Lock()
		delete(wsClients, c)
		lock.Unlock()
		_ = c.conn.Close()
		close(c.done)
	})
}

func (c *Client) readPump() {
	defer c.close()

	// 设置读取超时时间
	c.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	c.conn.SetPongHandler(func(string) error { c.conn.SetReadDeadline(time.Now().Add(60 * time.Second)); return nil })

	for {
		_, message, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				fmt.Printf("websocket closed unexpectedly: %v", err)
			} else {
				fmt.Println("读取websocket出错:", err)
			}
			break
		}

		// 检查收到的消息是否为心跳
		if string(message) == "heartbeat" {
			//fmt.Println("收到心跳，客户端活跃")
			c.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
			// 更新客户端的活跃时间，或执行其它心跳相关逻辑
		}
	}
}

func (c *Client) writePump() {
	defer c.close()

	// 设置心跳发送间隔
	heartbeatTicker := time.NewTicker(10 * time.Second)
	defer heartbeatTicker.Stop()

	for {
		select {
		case <-c.done:
			return
		case message := <-c.send:
			// 更新写入超时时间
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			err := c.conn.WriteJSON(message)
			if err != nil {
				// 如果写入websocket出错，输出错误并退出
				fmt.Println("发送到websocket出错:", err)
				return
			}
		case <-heartbeatTicker.C:
			// 发送心跳消息
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				// 如果写入心跳失败，输出错误并退出
				fmt.Println("发送心跳失败:", err)
				return
			}
			//fmt.Println("发送心跳，维持连接活跃")
		}
	}
}
