package config

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Migrator 将配置从版本 from 迁移到版本 to。
// 结构迁移必须基于结构化的 yaml.Node 操作，禁止字符串 contains / 行号 / 缩进 / 手工 append YAML。
//
// 与回写层（migrate_surgery.go）的分工：结构迁移由本文件的节点树操作完成
// （MigrateTree）；回写层把迁移后的节点树经 marshalNode 序列化为规范化排版
// （2 空格缩进、冒号后单空格、注释随节点保留），再过正确性门（语义 diff /
// 幂等 / DTO 等价）后才写盘。
type Migrator interface {
	CanMigrate(from, to int) bool
	Migrate(node *yaml.Node, from, to int) error
}

// legacyMigrator 处理 v0（无 version 字段的旧配置）→ v1 的迁移。
type legacyMigrator struct{}

func (legacyMigrator) CanMigrate(from, to int) bool { return from < 1 && to == 1 }

// Migrate 在根 mapping 补上 version: 1（结构化的节点操作）。
// 显式 version: 0 与缺失等价，直接更新为目标版本。
func (legacyMigrator) Migrate(root *yaml.Node, from, to int) error {
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return fmt.Errorf("invalid document node")
	}
	mapping := root.Content[0]
	if mapping.Kind != yaml.MappingNode {
		return fmt.Errorf("config root must be a mapping")
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == "version" {
			setVersionValue(mapping.Content[i+1], to)
			return nil
		}
	}
	mapping.Content = append([]*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "version"},
		{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", to)},
	}, mapping.Content...)
	return nil
}

// v1ToV2Migrator 处理 v1 → v2：纯键名规范化（不做结构扁平化）。
// settings 子树内非下划线命名的旧键按 v2KeyRenames 递归改名（含 visual_prefixs
// 等嵌套结构），根 version 改为 2；其余内容（值/注释/未知字段）原样保留。
type v1ToV2Migrator struct{}

func (v1ToV2Migrator) CanMigrate(from, to int) bool { return from == 1 && to == 2 }

func (v1ToV2Migrator) Migrate(root *yaml.Node, from, to int) error {
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return fmt.Errorf("invalid document node")
	}
	mapping := root.Content[0]
	if mapping.Kind != yaml.MappingNode {
		return fmt.Errorf("config root must be a mapping")
	}
	var settings, version *yaml.Node
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		switch mapping.Content[i].Value {
		case "settings":
			settings = mapping.Content[i+1]
		case "version":
			version = mapping.Content[i+1]
		}
	}
	if version == nil {
		return fmt.Errorf("v1 config has no version key")
	}
	if settings == nil || settings.Kind != yaml.MappingNode {
		return fmt.Errorf("v1 config has no settings mapping")
	}
	if err := renameV2Keys(settings); err != nil {
		return err
	}
	setVersionValue(version, to)
	return nil
}

// v2KeyRenames 是 v1→v2 键名规范化映射表（冻结，勿增删）：
// 非全小写下划线命名的旧键 → 全小写下划线 + 语义忠实旧名；只改键名，结构不变。
// t_audit / b_audit / a_audit / uploadpicv2_b64 等本已是小写下划线命名，不在表内。
// No_White_Response 在 Settings 与 VisualPrefixConfig 各出现一次，同名单条目覆盖两处。
var v2KeyRenames = map[string]string{
	"record_sampleRate":     "record_sample_rate",
	"record_bitRate":        "record_bit_rate",
	"No_White_Response":     "no_white_response",
	"AMsgRetryAsPMsg_Count": "a_msg_retry_as_p_msg_count",
	"enableChangeWord":      "enable_change_word",
	"defaultChangeWord":     "default_change_word",
	"t_COS_BUCKETNAME":      "t_cos_bucket_name",
	"t_COS_REGION":          "t_cos_region",
	"t_COS_SECRETID":        "t_cos_secret_id",
	"t_COS_SECRETKEY":       "t_cos_secret_key",
	"b_BOS_BUCKETNAME":      "b_bos_bucket_name",
	"b_BCE_AK":              "b_bce_ak",
	"b_BCE_SK":              "b_bce_sk",
	"a_OSS_EndPoint":        "a_oss_endpoint",
	"a_OSS_BucketName":      "a_oss_bucket_name",
	"a_OSS_AccessKeyId":     "a_oss_access_key_id",
	"a_OSS_AccessKeySecret": "a_oss_access_key_secret",
	"whiteList":             "white_list",
}

// renameV2Keys 只在允许改名的层级按 v2KeyRenames 改为规范名：
// settings mapping 的直接键，以及 settings.visual_prefixs 序列项的 mapping 直接键。
// 每个待改名节点必须是 MappingNode（不接受 Alias/Sequence/Scalar），异常形状 fail-closed 报错。
func renameV2Keys(settings *yaml.Node) error {
	if settings == nil || settings.Kind != yaml.MappingNode {
		return fmt.Errorf("settings must be a mapping")
	}
	renameMappingKeys(settings)

	vp, ok := mappingValue(settings, "visual_prefixs")
	if !ok || vp == nil {
		return nil
	}
	if vp.Kind == yaml.ScalarNode && vp.Tag == "!!null" {
		return nil
	}
	if vp.Kind != yaml.SequenceNode {
		return fmt.Errorf("visual_prefixs must be a sequence, got kind %v", vp.Kind)
	}
	for idx, item := range vp.Content {
		if item.Kind != yaml.MappingNode {
			return fmt.Errorf("visual_prefixs[%d] must be a mapping, got kind %v", idx, item.Kind)
		}
		if len(item.Content)%2 != 0 {
			return fmt.Errorf("visual_prefixs[%d] has unpaired mapping keys", idx)
		}
		renameMappingKeys(item)
	}
	return nil
}

// renameMappingKeys 只改写单个 mapping 的直接键名，不向下递归。
func renameMappingKeys(m *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if newName, ok := v2KeyRenames[m.Content[i].Value]; ok {
			m.Content[i].Value = newName
		}
	}
}

// setVersionValue 将 version 标量节点置为目标版本号。
func setVersionValue(node *yaml.Node, to int) {
	node.Tag = "!!int"
	node.Value = fmt.Sprintf("%d", to)
}

// migrators 已注册的迁移器（均为单步：from→to）。
var migrators = []Migrator{legacyMigrator{}, v1ToV2Migrator{}}

// Migrate 将节点树从当前版本单步迁移到目标版本；已在目标版本时为空操作。
// 多步升级（0→1→2）由调用处经 MigrateTree 循环链完成。
func Migrate(node *yaml.Node, to int) error {
	from := detectVersion(node)
	if from >= to {
		return nil
	}
	for _, m := range migrators {
		if m.CanMigrate(from, to) {
			if err := m.Migrate(node, from, to); err != nil {
				return newMigrationError(err)
			}
			return nil
		}
	}
	return newMigrationError(fmt.Errorf("no migrator from %d to %d", from, to))
}

// MigrateTree 是各调用处共用的链式入口：Migrate 只迁移单步（from→to），
// 此处沿版本链（0→1→2）逐步推进到 CurrentSchemaVersion；已达当前版本时空操作。
func MigrateTree(node *yaml.Node) error {
	// 迁移前先做结构安全检查（重复键/tag/alias/深度）；schema 与语义校验由各入口的
	// Check/Validate 负责，这里不拦非法业务值，保证迁移与校验单测可分离验证。
	if issues := checkStructure(node); len(issues) > 0 {
		return checkIssuesError(issues)
	}
	for v := detectVersion(node); v < CurrentSchemaVersion; v++ {
		if err := Migrate(node, v+1); err != nil {
			return err
		}
	}
	return nil
}

// detectVersion 读取根节点 version；缺失视为 0（legacy）。
func detectVersion(root *yaml.Node) int {
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return 0
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "version" {
			var v int
			_ = root.Content[i+1].Decode(&v)
			return v
		}
	}
	return 0
}

// v1BackupName 是 v1 原文件的固定备份名（同目录；已存在则覆盖）。
const v1BackupName = "config.yml.v1.bak"

// MigrateFile 将 path 配置文件原地迁移到 CurrentSchemaVersion（启动自动迁移入口）：
//   - 版本已 ≥ 当前版本：空操作（幂等，不写盘不备份；高于当前版本时另记一条警告日志）
//   - 版本低于当前版本：改名+升版本走节点树（oracle），回写经 marshalNode 输出规范化
//     排版（2 空格缩进、冒号后单空格、注释随节点保留；空行/对齐等手工格式不保留，
//     见 migrate_surgery.go），原文件备份为同目录 config.yml.v1.bak
//     （0600，已存在则覆盖），再原子写新版（临时文件 + rename）
//   - 任一步失败返回错误：启动路径（main.go）log.Fatalf 退出；热重载路径记录日志并跳过本次重载
func MigrateFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return newIOError(err)
	}
	if report := Check(data); !report.OK() {
		return report.Err()
	}
	root, err := ParseNode(data)
	if err != nil {
		return err
	}
	v := detectVersion(root)
	if v > CurrentSchemaVersion {
		log.Printf("config: 检测到配置版本 v%d 高于当前支持的 v%d，跳过迁移（请确认配置是否由更新版本的程序写入）", v, CurrentSchemaVersion)
		return nil
	}
	if v >= CurrentSchemaVersion {
		return nil
	}
	// oracle：节点树迁移结果作为回写的语义参照（结构语义仍走节点树）
	if err := MigrateTree(root); err != nil {
		return err
	}
	var oracle ConfigDTO
	if err := root.Decode(&oracle); err != nil {
		return newParseError(err)
	}
	// 回写：迁移后的节点树序列化为规范化排版，过正确性门后写盘
	out, err := marshalNode(root)
	if err != nil {
		return newParseError(err)
	}
	if err := migrationGates(data, out, &oracle); err != nil {
		return err
	}
	return atomicWriteWithBackup(path, out, filepath.Join(filepath.Dir(path), v1BackupName))
}
