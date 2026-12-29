package main

import (
	"fmt"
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

	if err := openBrowser(webuiURL); err != nil {
		mylog.Printf("webui: 打开浏览器失败: %v", err)
		return
	}
	mylog.Printf("webui: 已自动打开浏览器: %s", webuiURL)
}

// openBrowser 执行各平台打开命令；错误信息带上所用命令，便于排查。
// Windows 先试 rundll32（部分系统上 url.dll 关联不可用），失败回退 cmd /c start。
func openBrowser(webuiURL string) error {
	if runtime.GOOS == "windows" {
		rundll := exec.Command("rundll32", "url.dll,FileProtocolHandler", webuiURL)
		rundllErr := rundll.Run()
		if rundllErr == nil {
			return nil
		}
		mylog.Printf("webui: rundll32 打开浏览器失败，回退 cmd /c start: %v", rundllErr)
		start := exec.Command("cmd", "/c", "start", "", webuiURL)
		if startErr := start.Run(); startErr != nil {
			return fmt.Errorf("命令 %q 失败: %v；回退命令 %q 失败: %v", rundll.String(), rundllErr, start.String(), startErr)
		}
		return nil
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", webuiURL)
	} else {
		cmd = exec.Command("xdg-open", webuiURL)
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("命令 %q 失败: %w", cmd.String(), err)
	}
	return nil
}
