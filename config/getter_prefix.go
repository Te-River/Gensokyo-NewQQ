package config

import (
	"fmt"

	"github.com/hoshinonyaruko/gensokyo/structs"
)

// 获取 VV GetVwhitePrefixMode 的值
func GetVwhitePrefixMode() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to VwhitePrefixMode value.")
		return false
	}
	return instance.Settings.VwhitePrefixMode
}

// 获取 LinkPrefix
func GetLinkPrefix() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get LinkPrefix.")
		return ""
	}
	return instance.Settings.LinkPrefix
}

// 获取 LinkBots 数组
func GetLinkBots() []string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get LinkBots.")
		return nil
	}
	return instance.Settings.LinkBots
}

// 获取 VisualPrefixsBypass
func GetVisualPrefixsBypass() []string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to getVisualPrefixsBypass.")
		return nil
	}
	return instance.Settings.VisualPrefixsBypass
}

// 获取GetWhiteBypassRevers的值
func GetWhiteBypassRevers() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetWhiteBypassRevers value.")
		return false
	}
	return instance.Settings.WhiteBypassRevers
}

// 获取WhiteEnable的值
func GetWhiteEnable(index int) bool {
	mu.RLock()
	defer mu.RUnlock()

	// 检查instance或instance.Settings.WhiteEnable是否为nil
	if instance == nil || instance.Settings.WhiteEnable == nil {
		return true // 如果为nil，返回默认值true
	}

	// 调整索引以符合从0开始的数组索引
	adjustedIndex := index - 1

	// 检查索引是否在数组范围内
	if adjustedIndex >= 0 && adjustedIndex < len(instance.Settings.WhiteEnable) {
		return instance.Settings.WhiteEnable[adjustedIndex]
	}

	// 如果索引超出范围，返回默认值true
	return true
}

// 获取 LinkText
func GetLinkText() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get LinkText.")
		return ""
	}
	return instance.Settings.LinkText
}

// 获取GetLinkLines的值
func GetLinkLines() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to LinkLines value.")
		return 2 //默认2个一行
	}

	return instance.Settings.LinkLines
}

// 获取GetLinkNum的值
func GetLinkNum() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to LinkNum value.")
		return 6 //默认6个
	}

	return instance.Settings.LinkNum
}

// func replaceVisualPrefixsLine(configData []byte) ([]byte, bool) {
// 	// 定义新的 visual_prefixs 部分
// 	newVisualPrefixs := `  visual_prefixs :                  #虚拟前缀 与white_prefixs配合使用 处理流程自动忽略该前缀 remove_prefix remove_at 需为true时生效
//   - prefix: ""                      #虚拟前缀开头 例 你有3个指令 帮助 测试 查询 将 prefix 设置为 工具类 后 则可通过 工具类 帮助 触发机器人
//     white_list: [""]                 #开关状态取决于 white_prefix_mode 为每一个二级指令头设计独立的白名单
//     no_white_response : ""
//   - prefix: ""
//     white_list: [""]
//     no_white_response : ""
//   - prefix: ""
//     white_list: [""]
//     no_white_response : "" `

// 	// 将 byte 数组转换为字符串
// 	configStr := string(configData)

// 	// 按行分割 configStr
// 	lines := strings.Split(configStr, "\n")

// 	// 创建一个新的字符串构建器
// 	var newConfigData strings.Builder

// 	// 标记是否进行了替换
// 	replaced := false

// 	// 遍历所有行
// 	for _, line := range lines {
// 		// 检查是否是 visual_prefixs 开头的行
// 		if strings.HasPrefix(strings.TrimSpace(line), "visual_prefixs : [") {
// 			// 替换为新的 visual_prefixs 部分
// 			newConfigData.WriteString(newVisualPrefixs + "\n")
// 			replaced = true
// 			continue // 跳过原有行
// 		}
// 		newConfigData.WriteString(line + "\n")
// 	}

// 	// 返回新配置和是否发生了替换的标记
// 	return []byte(newConfigData.String()), replaced
// }

// 获取 LinkPic
func GetLinkPic() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get LinkPic.")
		return ""
	}
	return instance.Settings.LinkPic
}

// 获取 GetMusicPrefix
func GetMusicPrefix() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get MusicPrefix.")
		return ""
	}
	return instance.Settings.MusicPrefix
}

// 获取GetAutoLink的值
func GetAutoLink() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to AutoLink value.")
		return false
	}
	return instance.Settings.AutoLink
}

// 获取黑名单指令数组
func GetBlackPrefixs() []string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.BlackPrefixs
	}
	return nil // 返回nil，如果instance为nil
}

// 修改 GetVisualkPrefixs 函数以返回新类型
func GetVisualkPrefixs() []structs.VisualPrefixConfig {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		var varvisualPrefixes []structs.VisualPrefixConfig
		for _, vp := range instance.Settings.VisualPrefixs {
			varvisualPrefixes = append(varvisualPrefixes, structs.VisualPrefixConfig{
				Prefix:          vp.Prefix,
				WhiteList:       vp.WhiteList,
				NoWhiteResponse: vp.NoWhiteResponse,
			})
		}
		return varvisualPrefixes
	}
	return nil // 返回nil，如果instance为nil
}

// GetRemovePrefixValue 函数用于获取 remove_prefix 的配置值
func GetRemovePrefixValue() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get remove_prefix value.")
		return false // 或者可能是默认值，取决于您的应用程序逻辑
	}
	return instance.Settings.RemovePrefix
}

// 获取白名单开启状态
func GetWhitePrefixMode() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetWhitePrefixModes value.")
		return false
	}
	return instance.Settings.WhitePrefixMode
}

// 获取白名单指令数组
func GetWhitePrefixs() []string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.WhitePrefixs
	}
	return nil // 返回nil，如果instance为nil
}

// 获取黑名单开启状态
func GetBlackPrefixMode() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetBlackPrefixMode value.")
		return false
	}
	return instance.Settings.BlackPrefixMode
}

// 获取GetBindPrefix的值
func GetBindPrefix() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetBindPrefix value.")
		return "/bind"
	}
	return instance.Settings.BindPrefix
}

// 获取NoWhiteResponse的值
func GetNoWhiteResponse() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to NoWhiteResponse value.")
		return ""
	}
	return instance.Settings.NoWhiteResponse
}

// 获取GetUnlockPrefix
func GetUnlockPrefix() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to UnlockPrefix value.")
		return "/unlock"
	}
	return instance.Settings.UnlockPrefix
}

// 获取白名单例外群数组
func GetWhiteBypass() []int64 {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.WhiteBypass
	}
	return nil // 返回nil，如果instance为nil
}

// 获取GetMePrefix的值
func GetMePrefix() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetMePrefix value.")
		return "/me"
	}
	return instance.Settings.MePrefix
}

// GetStatusPrefix 获取状态指令前缀。
func GetStatusPrefix() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetStatusPrefix value.")
		return "/gskstatus"
	}
	return instance.Settings.StatusPrefix
}

// GetBroadcastPrefix 获取广播指令前缀。
func GetBroadcastPrefix() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetBroadcastPrefix value.")
		return "/gskbroadcast"
	}
	return instance.Settings.BroadcastPrefix
}
