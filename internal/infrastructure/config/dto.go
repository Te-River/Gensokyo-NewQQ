package config

import "github.com/hoshinonyaruko/gensokyo/structs"

// CurrentSchemaVersion 当前配置文件 schema 版本。
// v2 = v1 的纯键名规范化（非下划线旧键 → 全小写下划线规范名，映射表见 migrator.go v2KeyRenames），结构不变。
const CurrentSchemaVersion = 2

// ConfigDTO 是磁盘文件（config.yml）的直接映射，只对磁盘格式负责。
// 业务代码禁止直接读取 DTO；请通过 Snapshot.Config() 获取 RuntimeConfig。
type ConfigDTO struct {
	Version  int              `yaml:"version"`
	Settings structs.Settings `yaml:"settings"`
}
