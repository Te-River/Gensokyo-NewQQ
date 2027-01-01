package config

import (
	"fmt"
	"log"
	"os"
	"reflect"
	"strings"
	"sync"

	infraconfig "github.com/hoshinonyaruko/gensokyo/internal/infrastructure/config"
	"github.com/hoshinonyaruko/gensokyo/structs"
	"github.com/hoshinonyaruko/gensokyo/sys"
	"github.com/hoshinonyaruko/gensokyo/template"
	"gopkg.in/yaml.v3"
)

// 检查是否需要重启
func checkForRestart(changedFields []string) {
	for _, field := range changedFields {
		for _, restartField := range restartRequiredFields {
			if field == restartField {
				fmt.Println("Configuration change requires restart:", field)
				sys.RestartApplication() // 调用重启函数
				return
			}
		}
	}
}

// UpdateConfig 将配置写入文件
func UpdateConfig(conf *Config, path string) error {
	data, err := yaml.Marshal(conf)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// 去除Settings前缀
func stripSettingsPrefix(fieldName string) string {
	return strings.TrimPrefix(fieldName, "Settings.")
}

// compareConfigChanges 检查并返回发生变化的配置字段，处理嵌套结构体
func compareConfigChanges(prefix string, oldConfig interface{}, newConfig interface{}) []string {
	var changedFields []string

	oldVal := reflect.ValueOf(oldConfig)
	newVal := reflect.ValueOf(newConfig)

	// 解引用指针
	if oldVal.Kind() == reflect.Ptr {
		oldVal = oldVal.Elem()
	}
	if newVal.Kind() == reflect.Ptr {
		newVal = newVal.Elem()
	}

	// 遍历所有字段
	for i := 0; i < oldVal.NumField(); i++ {
		oldField := oldVal.Field(i)
		newField := newVal.Field(i)
		fieldType := oldVal.Type().Field(i)
		fieldName := fieldType.Name

		fullFieldName := fieldName
		if prefix != "" {
			fullFieldName = fmt.Sprintf("%s.%s", prefix, fieldName)
		}

		// 对于结构体字段递归比较
		if oldField.Kind() == reflect.Struct || newField.Kind() == reflect.Struct {
			subChanges := compareConfigChanges(fullFieldName, oldField.Interface(), newField.Interface())
			changedFields = append(changedFields, subChanges...)
		} else {
			// 打印将要比较的字段和它们的值
			//fmt.Printf("Comparing field: %s\nOld value: %v\nNew value: %v\n", fullFieldName, oldField.Interface(), newField.Interface())
			if !reflect.DeepEqual(oldField.Interface(), newField.Interface()) {
				//fmt.Println("-> Field changed")
				// 去除Settings前缀后添加到变更字段列表
				changedField := stripSettingsPrefix(fullFieldName)
				changedFields = append(changedFields, changedField)
			}
		}
	}

	return changedFields
}

// DeleteConfig 删除配置文件并创建一个新的配置文件模板
func DeleteConfig() error {
	configPath := ConfigPath()

	// 删除配置文件
	if err := os.Remove(configPath); err != nil {
		fmt.Println("Error removing config file:", err)
		return fmt.Errorf("删除配置文件失败: %w", err)
	}

	// 获取内网IP地址
	ip, err := sys.GetLocalIP()
	if err != nil {
		fmt.Println("Error retrieving the local IP address:", err)
		return fmt.Errorf("获取本机 IP 失败: %w", err)
	}

	// 将 <YOUR_SERVER_DIR> 替换成实际的内网IP地址
	configData := strings.Replace(template.ConfigTemplate, "<YOUR_SERVER_DIR>", ip, -1)

	// 创建一个新的配置文件模板 写到配置
	if err := os.WriteFile(configPath, []byte(configData), 0600); err != nil {
		fmt.Println("Error writing config.yml:", err)
		return fmt.Errorf("写入配置文件模板失败: %w", err)
	}

	sys.RestartApplication()

	return nil
}

// SetMasterIDs 设置 master ID 列表（用于测试）
func SetMasterIDs(ids []string) {
	mu.Lock()
	defer mu.Unlock()
	if instance != nil {
		instance.Settings.MasterID = ids
	}
}

// SetBindPrefix 设置 bind 命令前缀（用于测试）
func SetBindPrefix(prefix string) {
	mu.Lock()
	defer mu.Unlock()
	if instance != nil {
		instance.Settings.BindPrefix = prefix
	}
}

// SetMePrefix 设置 me 命令前缀（用于测试）
func SetMePrefix(prefix string) {
	mu.Lock()
	defer mu.Unlock()
	if instance != nil {
		instance.Settings.MePrefix = prefix
	}
}

// SetDisableWebUI 设置是否禁用 WebUI（用于测试）
func SetDisableWebUI(disabled bool) {
	mu.Lock()
	defer mu.Unlock()
	if instance != nil {
		instance.Settings.DisableWebui = disabled
	}
}

// ConfigPath 返回当前配置文件路径。
func ConfigPath() string {
	configPathMu.RLock()
	defer configPathMu.RUnlock()
	return configPath
}

type Config struct {
	Version  int              `yaml:"version"`
	Settings structs.Settings `yaml:"settings"`
}

var (
	instance *Config
	mu       sync.RWMutex

	configPathMu sync.RWMutex
	configPath   = "config.yml"
)

// SetConfigPath 设置配置文件路径的单一真源。
func SetConfigPath(p string) {
	configPathMu.Lock()
	configPath = p
	configPathMu.Unlock()
}

// CommentInfo 用于存储注释及其定位信息
type CommentBlock struct {
	Comments  []string // 一个或多个连续的注释
	TargetKey string   // 注释所指向的键（如果有）
	Offset    int      // 注释与目标键之间的行数
}

// LoadConfig 从文件中加载配置并初始化单例配置
func LoadConfig(path string, fastload bool) (*Config, error) {
	mu.Lock()
	defer mu.Unlock()

	configData, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	// 清理配置文件中因旧版 bug 产生的重复 settings:/version 行
	if cleaned := cleanupDuplicateSettings(configData); len(cleaned) != len(configData) {
		configData = cleaned
		_ = os.WriteFile(path, configData, 0600)
	}

	// 检查并替换视觉前缀行，如果有必要，后期会注释
	// var isChange bool
	// configData, isChange = replaceVisualPrefixsLine(configData)
	// if isChange {
	// 	// 如果配置文件已修改，重新写入修正后的数据
	// 	if err = os.WriteFile(path, configData, 0600); err != nil {
	// 		return nil, err // 处理写入错误
	// 	}
	// }

	// 安全检查：重复键/非法 tag/alias 或深度超限/schema 语义问题阻断加载，保留当前有效实例
	if report := infraconfig.Check(configData); !report.OK() {
		return nil, report.Err()
	}

	// 尝试解析配置数据
	conf := &Config{}
	if err = yaml.Unmarshal(configData, conf); err != nil {
		return nil, err
	}

	if !fastload {
		// 确保本地配置文件的完整性,添加新的字段
		if err = ensureConfigComplete(path); err != nil {
			return nil, err
		}
	} else {
		// 热重载：先完整校验临时结构，失败保留当前有效实例并返回错误
		if !isValidConfig(conf) {
			return nil, fmt.Errorf("config: 配置文件为空或缺少 version")
		}
		if err := infraconfig.Validate(infraconfig.ConfigDTO{Version: conf.Version, Settings: conf.Settings}); err != nil {
			return nil, err
		}
		if instance != nil {
			// 用现有的instance比对即将覆盖赋值的conf,用[]string返回配置发生了变化的配置项
			changedFields := compareConfigChanges("Settings", instance.Settings, conf.Settings)
			// 根据changedFields进行进一步的操作，在不支持热重载的字段实现自动重启
			if len(changedFields) > 0 {
				log.Printf("配置已变更的字段：%v", changedFields)
				checkForRestart(changedFields) // 检查变更字段是否需要重启
			}
		}
	}

	// 更新单例实例，即使它已经存在 更新前检查是否有效,vscode对文件的更新行为会触发2次文件变动
	// 第一次会让configData为空,迅速的第二次才是正常有值的configData
	if isValidConfig(conf) {
		instance = conf
	}

	return instance, nil
}

func isValidConfig(conf *Config) bool {
	// 确认config不为空且必要字段已设置
	return conf != nil && conf.Version != 0
}

// 不支持配置热重载的配置项
var restartRequiredFields = []string{
	"WsAddress", "WsToken", "ReconnectTimes", "HeartBeatInterval", "LaunchReconnectTimes",
	"AppID", "Uin", "Token", "ClientSecret", "ShardCount", "ShardID", "UseUin", "DisableWS",
	"TextIntent",
	"ServerDir", "Port", "BackupPort", "Lotus", "LotusPassword", "LotusWithoutIdmaps",
	"WsServerPath", "EnableWsServer", "WsServerToken",
	"IdentifyFile", "IdentifyAppids", "Crt", "Key",
	"DeveloperLog", "LogLevel", "SaveLogs",
	"DisableWebui", "Username", "Password",
	"Title", "CQParseMode", // 继续检查和增加
	"CustomDbEnabled", "CustomDbPath",
}

// ResetForTest 清除全局配置单例，供测试在清理阶段恢复未初始化状态（避免污染后续用例）。
func ResetForTest() {
	mu.Lock()
	instance = nil
	mu.Unlock()
}
