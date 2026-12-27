package main

import (
	"net"
	"net/url"
	"os/exec"
	"runtime"
	"time"

	"github.com/hoshinonyaruko/gensokyo/mylog"
)

// openbrowser.go — 启动时自动打开浏览器（auto_open_webui，架构契约 §4.7）。
// maybeOpenWebUI 在 goroutine 中运行：先轮询 webui 就绪（net.Dial tcp，200ms 间隔、
// 5s deadline，未就绪放弃+日志），再执行平台命令；exec 失败仅记警告，绝不 fatal、
// 绝不阻塞后续反向 WS dial。

func maybeOpenWebUI(webuiURL string) {
	if runtime.GOOS == "android" {
		return
	}
	u, err := url.Parse(webuiURL)
	if err != nil || u.Host == "" {
		mylog.Printf("webui: 自动打开浏览器失败，无法解析地址: %s", webuiURL)
		return
	}

	// 就绪轮询：server 已在 ListenAndServe goroutine 中启动，端口可能尚未绑定
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", u.Host, 500*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			mylog.Printf("webui: 自动打开浏览器放弃，5 秒内服务未就绪: %s", webuiURL)
			return
		}
		time.Sleep(200 * time.Millisecond)
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", webuiURL)
	case "darwin":
		cmd = exec.Command("open", webuiURL)
	default:
		cmd = exec.Command("xdg-open", webuiURL)
	}
	if err := cmd.Run(); err != nil {
		mylog.Printf("webui: 打开浏览器失败: %v", err)
		return
	}
	mylog.Printf("webui: 已自动打开浏览器: %s", webuiURL)
}
