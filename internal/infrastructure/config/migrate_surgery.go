package config

import (
	"bytes"
	"fmt"
	"reflect"

	"gopkg.in/yaml.v3"
)

// MigrateFile 的回写层：规范化排版序列化 + 正确性门。
// 旧实现（账本 #80）是字节级手术，为保住原文件的手工格式只动改名键行与版本行；
// 账本 #84 起（用户拍板）迁移输出统一为规范化排版：改名+升版本仍由节点树
// （MigrateTree）完成，输出经 marshalNode 以 2 空格缩进重序列化——冒号后单空格、
// 缩进两级制、注释随节点保留、流式数组与块标量保持原样式；空行、对齐、行尾符等
// 手工格式不再保留。正确性由 migrationGates 兜底；备份（config.yml.v1.bak）、
// 原子写与 fail-fast 语义不变（见 migrator.go MigrateFile）。

// migrationGates 是迁移输出的正确性门（任一不过返回错误，调用方不写盘不备份）：
//   - 输出文本可解析、可解码为 ConfigDTO，版本号 = CurrentSchemaVersion（术后解析 + 键落位）
//   - 与节点树迁移结果（oracle）语义等价：改名落位、值不变（DTO 深比较）
//   - 语义 diff 门：与原文树逐节点比对，只允许 v2KeyRenames 白名单改名与根版本值变更
//   - 幂等：输出再序列化字节不变（v2 配置重跑不变化）
func migrationGates(orig, out []byte, oracle *ConfigDTO) error {
	root, err := ParseNode(out)
	if err != nil {
		return err
	}
	var got ConfigDTO
	if err := root.Decode(&got); err != nil {
		return newParseError(err)
	}
	if v := detectVersion(root); v != CurrentSchemaVersion {
		return newMigrationError(fmt.Errorf("迁移输出 version = %d, want %d", v, CurrentSchemaVersion))
	}
	if !reflect.DeepEqual(*oracle, got) {
		return newMigrationError(fmt.Errorf("迁移输出与节点树迁移结果语义不等价（改名缺失或值被改动）"))
	}
	if err := semanticDiffGate(orig, out); err != nil {
		return err
	}
	again, err := marshalNode(root)
	if err != nil {
		return newParseError(err)
	}
	if !bytes.Equal(again, out) {
		return newMigrationError(fmt.Errorf("迁移输出不幂等：再序列化改变了字节"))
	}
	return nil
}

// semanticDiffGate 是语义 diff 门（取代旧逐行 diff 门——美化必然改动大量行的排版，
// 逐行比对不再成立）：原文树与输出树按位置逐节点比对，只允许两类变更：
//   - 键改名必须命中 v2KeyRenames 白名单（防越权改名，白名单外键名一律不得变化）
//   - 根 version 键：值允许升到当前版本；原文缺失（v0 配置）时允许输出首部补出
//
// 结构（mapping/sequence 层级与长度）与其余标量值必须逐字一致；
// 引号样式、缩进、注释、空行属于排版，不参与比对。
func semanticDiffGate(orig, out []byte) error {
	origRoot, err := ParseNode(orig)
	if err != nil {
		return err
	}
	outRoot, err := ParseNode(out)
	if err != nil {
		return err
	}
	origMap, outMap := documentMapping(origRoot), documentMapping(outRoot)
	if origMap == nil || outMap == nil {
		return newMigrationError(fmt.Errorf("语义 diff 门：配置根必须是 mapping"))
	}
	_, hasOrigVersion := mappingValue(origMap, "version")
	_, hasOutVersion := mappingValue(outMap, "version")
	if !hasOrigVersion && !hasOutVersion {
		return newMigrationError(fmt.Errorf("语义 diff 门：输出缺少 version 键"))
	}
	if !hasOrigVersion && hasOutVersion {
		// v0 补版本：legacyMigrator 在首部插入版本对，剥离后与原树对齐
		if outMap.Content[0].Value != "version" {
			return newMigrationError(fmt.Errorf("语义 diff 门：补出的 version 键不在首部"))
		}
		outMap = &yaml.Node{Kind: yaml.MappingNode, Content: outMap.Content[2:]}
	}
	if len(origMap.Content) != len(outMap.Content) {
		return newMigrationError(fmt.Errorf("语义 diff 门：键数量改变 %d -> %d",
			len(origMap.Content)/2, len(outMap.Content)/2))
	}
	return compareMappingPairs(origMap, outMap, true, diffScopeNone)
}

// diffScope 标记当前比对层允许的键改名范围：只有 settings 直接键与
// visual_prefixs 序列项 mapping 的直接键可以命中 v2KeyRenames，其余层级一律禁止改名。
type diffScope uint8

const (
	diffScopeNone diffScope = iota
	diffScopeSettings
	diffScopeVisualPrefix
	diffScopeVisualPrefixItem
)

// documentMapping 取文档根的 mapping 节点；根不是 mapping 时返回 nil。
func documentMapping(root *yaml.Node) *yaml.Node {
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return nil
	}
	if root.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	return root.Content[0]
}

// mappingValue 按键名取 mapping 的值节点。
func mappingValue(m *yaml.Node, key string) (*yaml.Node, bool) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1], true
		}
	}
	return nil, false
}

// compareMappingPairs 按位置比对两个 mapping 的键值对：两侧都必须是 MappingNode、
// 键数量必须一致（含嵌套 mapping，如 visual_prefixs 的每个子项），键名必须一致或
// 旧键在允许改名的层级命中 v2KeyRenames 且新键是其规范名；值递归比对。
// isRoot 时根 version 键跳过值比对（版本门已把输出钉在当前版本）。
func compareMappingPairs(a, b *yaml.Node, isRoot bool, scope diffScope) error {
	if a.Kind != yaml.MappingNode || b.Kind != yaml.MappingNode {
		return newMigrationError(fmt.Errorf("语义 diff 门：期望 mapping 节点，得到 %v -> %v", a.Kind, b.Kind))
	}
	if len(a.Content)%2 != 0 || len(b.Content)%2 != 0 {
		return newMigrationError(fmt.Errorf("语义 diff 门：mapping 键值对不成对 %d -> %d", len(a.Content), len(b.Content)))
	}
	if len(a.Content) != len(b.Content) {
		return newMigrationError(fmt.Errorf("语义 diff 门：mapping 键数量改变 %d -> %d",
			len(a.Content)/2, len(b.Content)/2))
	}
	for i := 0; i+1 < len(a.Content); i += 2 {
		ak, av := a.Content[i].Value, a.Content[i+1]
		bk, bv := b.Content[i].Value, b.Content[i+1]
		if isRoot && ak == "version" && bk == "version" {
			continue
		}
		if ak != bk {
			if scope != diffScopeSettings && scope != diffScopeVisualPrefixItem {
				return newMigrationError(fmt.Errorf("语义 diff 门：层级外键 %q 被越权改名为 %q", ak, bk))
			}
			renamed, ok := v2KeyRenames[ak]
			if !ok || renamed != bk {
				return newMigrationError(fmt.Errorf("语义 diff 门：键 %q 被越权改名为 %q", ak, bk))
			}
		}
		childScope := diffScopeNone
		if isRoot && ak == "settings" {
			childScope = diffScopeSettings
		} else if scope == diffScopeSettings && ak == "visual_prefixs" {
			childScope = diffScopeVisualPrefix
		}
		if err := compareNodes(av, bv, childScope); err != nil {
			return newMigrationError(fmt.Errorf("语义 diff 门：键 %q 的值被改动: %v", ak, err))
		}
	}
	return nil
}

// compareNodes 递归比对两个节点：类型一致、序列等长、标量值逐字一致。
func compareNodes(a, b *yaml.Node, scope diffScope) error {
	if a.Kind != b.Kind {
		return fmt.Errorf("节点类型 %v -> %v", a.Kind, b.Kind)
	}
	switch scope {
	case diffScopeSettings:
		if a.Kind != yaml.MappingNode || b.Kind != yaml.MappingNode {
			return fmt.Errorf("settings 必须是 mapping，得到 %v -> %v", a.Kind, b.Kind)
		}
	case diffScopeVisualPrefix:
		if a.Kind == yaml.ScalarNode && b.Kind == yaml.ScalarNode && a.Tag == "!!null" && b.Tag == "!!null" {
			return nil
		}
		if a.Kind != yaml.SequenceNode || b.Kind != yaml.SequenceNode {
			return fmt.Errorf("visual_prefixs 必须是 sequence，得到 %v -> %v", a.Kind, b.Kind)
		}
	case diffScopeVisualPrefixItem:
		if a.Kind != yaml.MappingNode || b.Kind != yaml.MappingNode {
			return fmt.Errorf("visual_prefixs 项必须是 mapping，得到 %v -> %v", a.Kind, b.Kind)
		}
	}
	switch a.Kind {
	case yaml.MappingNode:
		return compareMappingPairs(a, b, false, scope)
	case yaml.SequenceNode:
		if len(a.Content) != len(b.Content) {
			return fmt.Errorf("序列长度 %d -> %d", len(a.Content), len(b.Content))
		}
		itemScope := diffScopeNone
		if scope == diffScopeVisualPrefix {
			itemScope = diffScopeVisualPrefixItem
		}
		for i := range a.Content {
			if err := compareNodes(a.Content[i], b.Content[i], itemScope); err != nil {
				return err
			}
		}
	case yaml.AliasNode:
		if a.Value != b.Value {
			return fmt.Errorf("别名 %q -> %q", a.Value, b.Value)
		}
	default:
		if a.Value != b.Value {
			return fmt.Errorf("标量值 %q -> %q", a.Value, b.Value)
		}
	}
	return nil
}
