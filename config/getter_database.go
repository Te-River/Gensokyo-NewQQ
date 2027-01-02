package config

import (
	"fmt"
)

// GetCustomDbPath 获取自定义数据库目录路径
func GetCustomDbPath() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetCustomDbPath value.")
		return ""
	}
	return instance.Settings.CustomDbPath
}

// GetCustomDbEnabled 获取自定义数据库位置开关
func GetCustomDbEnabled() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetCustomDbEnabled value.")
		return false
	}
	return instance.Settings.CustomDbEnabled
}
