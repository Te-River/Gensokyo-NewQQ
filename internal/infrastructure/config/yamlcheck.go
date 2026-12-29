package config

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// CheckIssue 是一条配置检查问题（阻断性错误或警告）。
type CheckIssue struct {
	Path    string
	Message string
}

// CheckReport 是配置检查结果。Unknown 只列未知键（启动兼容，不阻断），
// Problems 为阻断性错误，Warnings 为不阻断提示。
type CheckReport struct {
	Version  int
	Unknown  []string
	Problems []CheckIssue
	Warnings []CheckIssue
}

// OK 报告是否无阻断性错误。
func (r *CheckReport) OK() bool { return len(r.Problems) == 0 }

// Err 将首个阻断性问题转换为带 Kind 的 *Error；无阻断问题时返回 nil。
func (r *CheckReport) Err() error {
	if r.OK() {
		return nil
	}
	return checkIssuesError(r.Problems)
}

func checkIssuesError(issues []CheckIssue) error {
	first := issues[0]
	kind := KindValidation
	switch {
	case strings.HasPrefix(first.Message, "YAML 解析失败"),
		strings.HasPrefix(first.Message, "配置内容为空"),
		strings.HasPrefix(first.Message, "配置根节点"),
		strings.HasPrefix(first.Message, "读取配置文件失败"):
		kind = KindParse
	}
	msg := first.Message
	if first.Path != "" {
		msg = first.Path + ": " + msg
	}
	return &Error{Kind: kind, Path: first.Path, Msg: msg}
}

const (
	checkMaxDepth        = 64
	checkAliasNodeBudget = 1000
)

// standardYAMLTags 是允许出现在配置树中的标准 tag（含 merge key 与空 tag）。
var standardYAMLTags = map[string]bool{
	"":                            true,
	"!!str":                       true,
	"!!int":                       true,
	"!!float":                     true,
	"!!bool":                      true,
	"!!null":                      true,
	"!!map":                       true,
	"!!seq":                       true,
	"!!timestamp":                 true,
	"!!merge":                     true,
	"tag:yaml.org,2002:str":       true,
	"tag:yaml.org,2002:int":       true,
	"tag:yaml.org,2002:float":     true,
	"tag:yaml.org,2002:bool":      true,
	"tag:yaml.org,2002:null":      true,
	"tag:yaml.org,2002:map":       true,
	"tag:yaml.org,2002:seq":       true,
	"tag:yaml.org,2002:timestamp": true,
	"tag:yaml.org,2002:merge":     true,
}

// Check 对配置内容做纯内存安全检查（不迁移、不写盘）。
func Check(data []byte) *CheckReport {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return &CheckReport{Problems: []CheckIssue{{Message: "YAML 解析失败: " + err.Error()}}}
	}
	report := inspectDocument(&doc)

	if report.Version > CurrentSchemaVersion {
		report.Warnings = append(report.Warnings, CheckIssue{
			Path:    "version",
			Message: fmt.Sprintf("配置版本 v%d 高于当前支持的 v%d，将跳过迁移（请确认配置是否由更新版本的程序写入）", report.Version, CurrentSchemaVersion),
		})
	} else if report.Version < CurrentSchemaVersion {
		report.Warnings = append(report.Warnings, CheckIssue{
			Path:    "version",
			Message: fmt.Sprintf("配置版本 v%d 低于当前支持的 v%d，加载时将自动迁移", report.Version, CurrentSchemaVersion),
		})
	}

	// 结构层已有阻断问题时不继续解码，避免异常节点树触发解码器副作用。
	if len(report.Problems) > 0 {
		return report
	}

	var dto ConfigDTO
	if err := doc.Content[0].Decode(&dto); err != nil {
		report.Problems = append(report.Problems, CheckIssue{Message: "配置解码失败: " + err.Error()})
		return report
	}
	if err := Validate(dto); err != nil {
		issue := CheckIssue{Message: err.Error()}
		var ce *Error
		if errors.As(err, &ce) {
			issue.Path = ce.Path
		}
		report.Problems = append(report.Problems, issue)
	}
	return report
}

// inspectDocument 做结构与未知键检查（不含版本警告与 schema/语义校验）。
func inspectDocument(doc *yaml.Node) *CheckReport {
	report := &CheckReport{}
	if doc == nil || doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		report.Problems = append(report.Problems, CheckIssue{Message: "配置内容为空或缺少文档根节点"})
		return report
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		report.Problems = append(report.Problems, CheckIssue{Message: "配置根节点必须是 mapping"})
		return report
	}
	report.Version = detectVersion(doc)

	w := &checkWalker{
		report:      report,
		version:     report.Version,
		activeAlias: make(map[*yaml.Node]bool),
	}
	w.walk(root, "", 1, false, reflect.TypeOf(ConfigDTO{}), true)
	return report
}

// checkStructure 仅返回结构安全检查的阻断问题（迁移前门使用）。
func checkStructure(doc *yaml.Node) []CheckIssue {
	return inspectDocument(doc).Problems
}

// CheckFile 读取并检查配置文件；文件不存在或不可读记入 Problems。
func CheckFile(path string) *CheckReport {
	data, err := os.ReadFile(path)
	if err != nil {
		return &CheckReport{Problems: []CheckIssue{{Path: path, Message: "读取配置文件失败: " + err.Error()}}}
	}
	return Check(data)
}

type checkWalker struct {
	report          *CheckReport
	version         int
	activeAlias     map[*yaml.Node]bool
	expandedNodes   int
	budgetExhausted bool
}

func (w *checkWalker) addProblem(path, msg string) {
	w.report.Problems = append(w.report.Problems, CheckIssue{Path: path, Message: msg})
}

func (w *checkWalker) checkTag(n *yaml.Node, path string) {
	if !standardYAMLTags[n.Tag] {
		w.addProblem(path, fmt.Sprintf("不允许的 YAML tag %q", n.Tag))
	}
}

func (w *checkWalker) walk(n *yaml.Node, path string, depth int, inAlias bool, typ reflect.Type, root bool) {
	if n == nil {
		return
	}
	if depth > checkMaxDepth {
		w.addProblem(path, fmt.Sprintf("YAML 嵌套深度超过上限 %d", checkMaxDepth))
		return
	}
	if inAlias {
		w.expandedNodes++
		if w.expandedNodes > checkAliasNodeBudget {
			if !w.budgetExhausted {
				w.budgetExhausted = true
				w.addProblem(path, fmt.Sprintf("alias 展开节点数超过上限 %d", checkAliasNodeBudget))
			}
			return
		}
	}
	w.checkTag(n, path)

	switch n.Kind {
	case yaml.DocumentNode:
		for _, child := range n.Content {
			w.walk(child, path, depth+1, inAlias, typ, root)
		}
	case yaml.AliasNode:
		target := n.Alias
		if target == nil {
			w.addProblem(path, "alias 节点未解析到目标")
			return
		}
		if w.activeAlias[target] {
			w.addProblem(path, "检测到 alias 循环引用")
			return
		}
		w.activeAlias[target] = true
		w.walk(target, path, depth+1, true, typ, false)
		delete(w.activeAlias, target)
	case yaml.SequenceNode:
		elemType := sequenceElemType(typ)
		for _, child := range n.Content {
			w.walk(child, path, depth+1, inAlias, elemType, false)
		}
	case yaml.MappingNode:
		w.walkMapping(n, path, depth, inAlias, typ, root)
	case yaml.ScalarNode:
		// 标量无需继续下探；tag 已校验。
	default:
		w.addProblem(path, fmt.Sprintf("未知的 YAML 节点类型 %v", n.Kind))
	}
}

func (w *checkWalker) walkMapping(n *yaml.Node, path string, depth int, inAlias bool, typ reflect.Type, root bool) {
	if len(n.Content)%2 != 0 {
		w.addProblem(path, "mapping 键值对不成对")
		return
	}
	var fields map[string]reflect.Type
	if t := unwrapType(typ); t != nil && t.Kind() == reflect.Struct {
		fields = structYAMLFields(t)
	}

	// 第一遍：校验键节点，收齐显式键与 merge 源，再按 YAML merge 语义判定：
	// 仅同名显式键冲突、或 merge 源之间冲突为阻断问题；显式键覆盖 merge 键放行并记警告。
	explicit := make(map[string]bool)
	var explicitOrder []string
	var mergeSources [][]string
	for i := 0; i+1 < len(n.Content); i += 2 {
		keyNode, valNode := n.Content[i], n.Content[i+1]
		keyPath := joinCheckPath(path, keyNode.Value)
		w.checkTag(keyNode, keyPath)
		if keyNode.Kind != yaml.ScalarNode {
			w.addProblem(keyPath, fmt.Sprintf("mapping 键必须是标量，得到 %v", keyNode.Kind))
			continue
		}
		if keyNode.Tag == "!!merge" {
			var mergeKeys []string
			if !collectMergeKeys(valNode, make(map[*yaml.Node]bool), &mergeKeys, 0) {
				w.addProblem(keyPath, "merge key 引用了异常或循环的 alias")
			}
			mergeSources = append(mergeSources, mergeKeys)
			continue
		}
		key := keyNode.Value
		if explicit[key] {
			w.addProblem(keyPath, fmt.Sprintf("重复键 %q", key))
			continue
		}
		explicit[key] = true
		explicitOrder = append(explicitOrder, key)
	}
	mergedCount := make(map[string]int)
	for _, keys := range mergeSources {
		for _, mk := range keys {
			mergedCount[mk]++
			if mergedCount[mk] == 2 {
				w.addProblem(joinCheckPath(path, mk), fmt.Sprintf("重复键 %q（merge 源冲突）", mk))
			}
		}
	}
	if !inAlias {
		for _, key := range explicitOrder {
			if mergedCount[key] > 0 {
				w.report.Warnings = append(w.report.Warnings, CheckIssue{
					Path:    joinCheckPath(path, key),
					Message: fmt.Sprintf("显式键 %q 覆盖了 merge key 展开的值", key),
				})
			}
		}
	}

	// 第二遍：递归检查值、收集未知键。
	for i := 0; i+1 < len(n.Content); i += 2 {
		keyNode, valNode := n.Content[i], n.Content[i+1]
		if keyNode.Kind != yaml.ScalarNode {
			continue
		}
		key := keyNode.Value
		keyPath := joinCheckPath(path, key)
		if keyNode.Tag == "!!merge" {
			w.walk(valNode, keyPath, depth+1, inAlias, nil, false)
			continue
		}

		var childType reflect.Type
		known := false
		if fields != nil {
			var ok bool
			childType, ok = fields[key]
			known = ok
		}
		if fields != nil && !known {
			if w.version < CurrentSchemaVersion && isLegacyRenameKey(key) {
				known = true
			} else if !inAlias {
				w.report.Unknown = append(w.report.Unknown, keyPath)
			}
		}

		valPath := keyPath
		// settings 是配置内容的业务根：未知键路径按用户视角去掉该层前缀。
		if root && key == "settings" {
			valPath = ""
		}
		w.walk(valNode, valPath, depth+1, inAlias, childType, false)
	}
}

func isLegacyRenameKey(key string) bool {
	_, ok := v2KeyRenames[key]
	return ok
}

func joinCheckPath(parent, key string) string {
	if parent == "" {
		return key
	}
	return parent + "." + key
}

func unwrapType(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return t
}

func sequenceElemType(t reflect.Type) reflect.Type {
	t = unwrapType(t)
	if t == nil {
		return nil
	}
	if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		return t.Elem()
	}
	return nil
}

// structYAMLFields 读取结构体 yaml tag 白名单（键名 → 字段类型）。
func structYAMLFields(t reflect.Type) map[string]reflect.Type {
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	fields := make(map[string]reflect.Type, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("yaml")
		if tag == "-" {
			continue
		}
		name := strings.SplitN(tag, ",", 2)[0]
		if name == "" {
			continue
		}
		fields[name] = f.Type
	}
	return fields
}

// collectMergeKeys 收集 merge key 展开后的键名；遇到循环 alias 返回 false。
func collectMergeKeys(n *yaml.Node, active map[*yaml.Node]bool, keys *[]string, depth int) bool {
	if n == nil || depth > checkMaxDepth {
		return false
	}
	switch n.Kind {
	case yaml.AliasNode:
		if n.Alias == nil || active[n.Alias] {
			return false
		}
		active[n.Alias] = true
		ok := collectMergeKeys(n.Alias, active, keys, depth+1)
		delete(active, n.Alias)
		return ok
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind == yaml.ScalarNode && k.Tag == "!!merge" {
				if !collectMergeKeys(n.Content[i+1], active, keys, depth+1) {
					return false
				}
				continue
			}
			*keys = append(*keys, k.Value)
		}
		return true
	case yaml.SequenceNode:
		for _, child := range n.Content {
			if !collectMergeKeys(child, active, keys, depth+1) {
				return false
			}
		}
		return true
	}
	return false
}
