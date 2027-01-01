package config

import (
	"fmt"
)

// 获取 HTTP 超时时间
func GetHttpTimeOut() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get HTTP timeout.")
		return 5
	}
	return instance.Settings.HttpTimeOut
}

// 获取 HTTP 版本
func GetHttpVersion() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get HTTP version.")
		return 11
	}
	return instance.Settings.HttpVersion
}

// 获取 POST 密钥数组
func GetPostSecret() []string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get POST secret.")
		return nil
	}
	return instance.Settings.PostSecret
}

// 获取 POST URL 数组
func GetPostUrl() []string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get POST URL.")
		return nil
	}
	return instance.Settings.PostUrl
}

// 获取LaunchReconectTimes
func GetLaunchReconectTimes() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to LaunchReconectTimes value.")
		return 3
	}
	return instance.Settings.LaunchReconectTimes
}

// 获取GetHeartBeatInterval的值
func GetHeartBeatInterval() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to HeartBeatInterval value.")
		return 5
	}
	return instance.Settings.HeartBeatInterval
}

// 获取 HTTP 访问令牌
func GetHTTPAccessToken() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get HTTP access token.")
		return ""
	}
	return instance.Settings.AccessToken
}

// 获取 HTTP 地址
func GetHttpAddress() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get HTTP address.")
		return ""
	}
	return instance.Settings.HttpAddress
}

// 获取 POST 最大重试次数数组
func GetPostMaxRetries() []int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get POST max retries.")
		return nil
	}
	return instance.Settings.PostMaxRetries
}

func GetForceSsl() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to ForceSSL value.")
		return false
	}
	return instance.Settings.ForceSSL
}

// 获取LotusWithoutUploadPic的值
func GetLotusWithoutUploadPic() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to LotusWithoutUploadPic value.")
		return false
	}
	return instance.Settings.LotusWithoutUploadPic
}

// 获取UnionWebhook的值
func GetUnionWebhook() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to UnionWebhook value.")
		return "0"
	}
	return instance.Settings.UnionWebhook
}

func GetHttpPortAfterSsl() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get HttpPortAfterSSL.")
		return "444" // 或者返回一个默认的 ImageLimit 值
	}

	return instance.Settings.HttpPortAfterSSL
}

// 获取IdentifyAppids的值
func GetIdentifyAppids() []int64 {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.IdentifyAppids
	}
	return nil // 返回nil，如果instance为nil
}

// 获取 POST 重试间隔数组
func GetPostRetriesInterval() []int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get POST retries interval.")
		return nil
	}
	return instance.Settings.PostRetriesInterval
}

// 获取GetLotusGrpc的值
func GetLotusGrpc() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to LotusGrpc value.")
		return false
	}
	return instance.Settings.LotusGrpc
}

// 获取LotusWithoutIdmaps开关
func GetLotusWithoutIdmaps() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to LotusWithoutIdmaps value.")
		return false
	}
	return instance.Settings.LotusWithoutIdmaps
}

// 获取port的值
func GetPortValue() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get port value.")
		return ""
	}
	return instance.Settings.Port
}

// 获取ForceVerifyImageResource状态
func GetForceVerifyImageResource() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get ForceVerifyImageResource value.")
		return false
	}
	return instance.Settings.ForceVerifyImageResource
}

// 获取port的值
func GetEnableWsServer() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get port value.")
		return false
	}
	return instance.Settings.EnableWsServer
}

// 获取WsToken
func GetWsToken() []string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.WsToken
	}
	return nil // 返回nil，如果instance为nil
}

// 获取gensokyo服务的地址
func GetServer_dir() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get upload directory.")
		return ""
	}
	return instance.Settings.Server_dir
}

// 获取ws地址数组
func GetWsAddress() []string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.WsAddress
	}
	return nil // 返回nil，如果instance为nil
}

// 获取IPurl显示开启状态
func GetVisibleIP() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetVisibleIP value.")
		return false
	}
	return instance.Settings.VisibleIp
}

// 获取lotus的值
func GetLotusValue() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get lotus value.")
		return false
	}
	return instance.Settings.Lotus
}

// 获取WsServerToken的值
func GetWsServerToken() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get WsServerToken value.")
		return ""
	}
	return instance.Settings.WsServerToken
}

// 获取GetLotusPassword的值
func GetLotusPassword() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetLotusPassword value.")
		return ""
	}
	return instance.Settings.LotusPassword
}

// 获取FrpPort的值
func GetFrpPort() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetFrpPort value.")
		return "0"
	}
	return instance.Settings.FrpPort
}

// 获取GetReconnecTimes的值
func GetReconnecTimes() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to ReconnecTimes value.")
		return 50
	}
	return instance.Settings.ReconnecTimes
}

// 获取GetWsServerPath的值
func GetWsServerPath() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetWsServerPath value.")
		return ""
	}
	return instance.Settings.WsServerPath
}

// 获取crt路径
func GetCrtPath() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get crt path.")
		return ""
	}
	return instance.Settings.Crt
}

// 获取identify_file的值
func GetIdentifyFile() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get identify file name.")
		return false
	}
	return instance.Settings.IdentifyFile
}

// GetLotusPort retrieves the LotusPort setting from your singleton instance.
func GetBackupPort() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get LotusPort.")
		return ""
	}

	return instance.Settings.BackupPort
}

// 获取key路径
func GetKeyPath() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get key path.")
		return ""
	}
	return instance.Settings.Key
}
