package config

import (
	"fmt"

	"github.com/hoshinonyaruko/gensokyo/sys"
)

// GetLogColorEnabled 获取是否开启日志彩色
func GetLogColorEnabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return true // 默认开启
	}
	return instance.Settings.LogColorEnabled
}

// 获取 LogSuffixPerMins
func GetLogSuffixPerMins() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get LogSuffixPerMins.")
		return 0
	}
	return instance.Settings.LogSuffixPerMins
}

// 获取 GetAutoOpenWebui 的值
func GetAutoOpenWebui() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetAutoOpenWebui value.")
		return false
	}
	return instance.Settings.AutoOpenWebui
}

// GetLogMaxAgeDays 获取日志最大保存天数
func GetLogMaxAgeDays() int {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return 7
	}
	if instance.Settings.LogMaxAgeDays <= 0 {
		return 7
	}
	return instance.Settings.LogMaxAgeDays
}

// GetLogSlowEventThresholdMS 获取慢事件阈值
func GetLogSlowEventThresholdMS() int {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return 500
	}
	if instance.Settings.LogSlowEventThresholdMS <= 0 {
		return 500
	}
	return instance.Settings.LogSlowEventThresholdMS
}

// GetLogKeepFiles 获取本地旧日志文件最大保留个数
func GetLogKeepFiles() int {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return 12
	}
	if instance.Settings.LogKeepFiles <= 0 {
		return 12
	}
	return instance.Settings.LogKeepFiles
}

// GetLogMaxSizeMB 获取日志单文件最大大小
func GetLogMaxSizeMB() int {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return 24
	}
	if instance.Settings.LogMaxSizeMB <= 0 {
		return 24
	}
	return instance.Settings.LogMaxSizeMB
}

// 获取 GetDisableWebui 的值
func GetDisableWebui() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetDisableWebui value.")
		return false
	}
	return instance.Settings.DisableWebui
}

// ComposeWebUIURLv2 组合webui的完整访问地址
// 参数 useBackupPort 控制是否使用备用端口
func ComposeWebUIURLv2(useBackupPort bool) string {
	ip, _ := sys.GetPublicIP()

	var port string
	if useBackupPort {
		port = GetBackupPort()
	} else {
		port = GetPortValue()
	}

	// 判断端口是不是443，如果是，则使用https协议
	protocol := "http"
	if port == "443" {
		protocol = "https"
	}

	// 组合出完整的URL
	return fmt.Sprintf("%s://%s:%s/webui", protocol, ip, port)
}

// ComposeWebUIURL 组合本地/内网 webui 的完整访问地址
// 参数 useBackupPort 控制是否使用备用端口
// 主机固定 127.0.0.1：server_dir 是 SSL 域名目录配置（默认 <YOUR_SERVER_DIR> 占位），
// 不能当本机主机名用；公网地址走 ComposeWebUIURLv2
func ComposeWebUIURL(useBackupPort bool) string {
	var port string
	if useBackupPort {
		port = GetBackupPort()
	} else {
		port = GetPortValue()
	}

	// 判断端口是不是443，如果是，则使用https协议
	protocol := "http"
	if port == "443" {
		protocol = "https"
	}

	// 组合出完整的URL
	return fmt.Sprintf("%s://%s:%s/webui", protocol, "127.0.0.1", port)
}

// 开发者日志
func GetDeveloperLog() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get developer log status.")
		return false
	}
	return instance.Settings.DeveloperLog
}

// GetServerUserName 获取服务器用户名
func GetServerUserName() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get server user name.")
		return ""
	}
	return instance.Settings.Username
}

// 获取GetSaveLogs的值
func GetLogLevel() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetLogLevel value.")
		return 2
	}
	return instance.Settings.LogLevel
}

// 获取GetSaveLogs的值
func GetSaveLogs() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetSaveLogs value.")
		return false
	}
	return instance.Settings.SaveLogs
}

// GetServerUserPassword 获取服务器用户密码
func GetServerUserPassword() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get server user password.")
		return ""
	}
	return instance.Settings.Password
}
