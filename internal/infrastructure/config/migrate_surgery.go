package config

import (
	"bytes"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// MigrateFile 的回写层：字节级手术。
// 节点树重序列化管线会把原文件的手工格式归一化（空行丢失、注释对齐丢失、
// `key : value` 变 `key: value`、追加尾随空格），多年手养的配置观感差；
// 手术只在原文上做两类变更——键 token 级替换与版本行处理——且只碰 oracle 实际改动的行
// （行白名单，见 surgeryTargets）；其余字节一律原样保留，
// 正确性由 oracle 语义等价门、逐行 diff 门与解析/解码门共同兜底（见 surgeryGates）。

// surgeryKeyRe 匹配行首旧键：缩进 + 旧键 + 冒号（大小写敏感；冒号前允许空格/制表符）。
// 冒号锚点防止误匹配更长的键前缀（如 whiteListX: 不会命中 whiteList）。
var surgeryKeyRe = regexp.MustCompile(func() string {
	keys := make([]string, 0, len(v2KeyRenames))
	for k := range v2KeyRenames {
		keys = append(keys, regexp.QuoteMeta(k))
	}
	sort.Strings(keys)
	return `^([ \t]*)(` + strings.Join(keys, "|") + `)([ \t]*:)`
}())

// versionLineRe 匹配顶层版本行：只有列 0 的 version 键才是版本行；
// 嵌套同名键（用户自建的二级结构 version 字段）不是版本行，不得改动。
var versionLineRe = regexp.MustCompile(`^version[ \t]*:[ \t]*`)

// v2CanonicalNames 是 v2KeyRenames 的值集合（规范名），用于在 oracle 树中识别
// 「已是规范命名」的键节点。
var v2CanonicalNames = func() map[string]bool {
	names := make(map[string]bool, len(v2KeyRenames))
	for _, v := range v2KeyRenames {
		names[v] = true
	}
	return names
}()

// surgeryTargets 从 oracle 节点树（MigrateTree 之后）收集手术允许触碰的行号集合（1-based）。
// yaml.Node.Line 与文本行号对齐（文档标记/注释行/空行/CRLF 均不使其偏移），行号即文本行序。
//   - renameLines：键名已是规范名的 mapping 键节点行号。迁移后这些行要么是 oracle 实际改名的键，
//     要么是原本就规范的键——后者不匹配改名正则（正则只认旧键），纳入白名单无副作用。
//     oracle 不改的旧键（如 settings 外顶层同名单条目）与形似旧键的内容行（块标量内容行、
//     多行引号标量续行——它们不是键节点）天然不在集合内，手术不动它们；
//     真实键漏改由语义门 DTO 漂移 fail-closed 兜底。
//   - versionLine：根 version 键节点行号。无版本键（v0）或版本键为 legacyMigrator 合成节点
//     （合成节点无行号）时返回 0，手术走首部插入版本行路径。
func surgeryTargets(root *yaml.Node) (renameLines map[int]bool, versionLine int) {
	renameLines = make(map[int]bool)
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return renameLines, 0
	}
	mapping := root.Content[0]
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == "version" {
			versionLine = mapping.Content[i].Line
		}
	}
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				if v2CanonicalNames[n.Content[i].Value] {
					renameLines[n.Content[i].Line] = true
				}
				walk(n.Content[i+1])
			}
		case yaml.SequenceNode:
			for _, child := range n.Content {
				walk(child)
			}
		}
	}
	walk(mapping)
	return renameLines, versionLine
}

// surgeryMigrate 在原始配置文本上做字节级 v1→v2 迁移：
//   - 18 个旧键：仅处理 oracle 实际改名的行（行号 ∈ renameLines）——键 token 替换为规范名，
//     该行其余字节（值、注释、对齐、尾随空格）原样保留；
//   - 版本行：仅处理 oracle 的根版本键行（行号 == versionLine）——值 token 改为 2，
//     保留该行缩进/冒号空格/注释/尾随空格；无版本键（v0 配置）时在文件首部插入一行
//     模板风格的 `version: 2`（行尾符跟随原文件）
//   - 其余字节（空行、分节注释、缩进、引号、行尾符）一律原样保留——匹配改名/版本正则
//     但行号不在 oracle 集合内的行（块标量内容行、多行引号标量续行、settings 外旧键等）不动
//
// renameLines/versionLine 由 surgeryTargets 从 oracle 树收集（MigrateFile 在 MigrateTree 之后取）。
// 本函数不做正确性判断，由 surgeryGates 裁决。
func surgeryMigrate(data []byte, renameLines map[int]bool, versionLine int) []byte {
	lines := strings.Split(string(data), "\n")
	hasVersion := false
	for i, line := range lines {
		lineNo := i + 1
		switch {
		case versionLineRe.MatchString(line) && lineNo == versionLine:
			hasVersion = true
			lines[i] = versionSurgeryLine(line)
		case surgeryKeyRe.MatchString(line) && renameLines[lineNo]:
			lines[i] = renameSurgeryLine(line)
		}
	}
	joined := []byte(strings.Join(lines, "\n"))
	if hasVersion {
		return joined
	}
	// 版本行未被处理（v0 无版本键）：首部插入模板风格版本行
	newline := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		newline = "\r\n"
	}
	return append([]byte("version: 2"+newline), joined...)
}

// renameSurgeryLine 把行首旧键 token 替换为规范名，该行其余字节原样保留。
func renameSurgeryLine(line string) string {
	m := surgeryKeyRe.FindStringSubmatchIndex(line)
	if m == nil {
		return line
	}
	return line[:m[4]] + v2KeyRenames[line[m[4]:m[5]]] + line[m[5]:]
}

// versionSurgeryLine 把版本行的值 token 替换为 2，缩进、冒号空格、注释、尾随空格原样保留。
func versionSurgeryLine(line string) string {
	m := versionLineRe.FindStringSubmatchIndex(line)
	if m == nil {
		return line
	}
	prefix, rest := line[:m[1]], line[m[1]:]
	end := versionValueEnd(rest)
	if end == 0 {
		// 空值（version: / version: # 注释）：补上 2，同时保证冒号空格与注释分隔
		ins := "2"
		if prefix[len(prefix)-1] != ' ' && prefix[len(prefix)-1] != '\t' {
			ins = " 2"
		}
		if strings.HasPrefix(rest, "#") {
			ins += " "
		}
		return prefix + ins + rest
	}
	return prefix + "2" + rest[end:]
}

// versionValueEnd 返回值 token 的结束位置（不含尾部空白/注释/行尾符）。
// 引号值取到闭引号为止；裸值遇到空白、行尾符或前方有空格的 # 注释为止；
// 值位置直接是 # 表示空值。
func versionValueEnd(rest string) int {
	if rest == "" || rest[0] == '#' {
		return 0
	}
	if rest[0] == '"' || rest[0] == '\'' {
		for i := 1; i < len(rest); i++ {
			if rest[i] == rest[0] {
				return i + 1
			}
		}
		return len(rest)
	}
	for i := 0; i < len(rest); i++ {
		switch {
		case rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\r':
			return i
		case rest[i] == '#' && i > 0 && (rest[i-1] == ' ' || rest[i-1] == '\t'):
			return i
		}
	}
	return len(rest)
}

// surgeryGates 是手术输出的正确性门（任一不过返回错误，调用方不写盘不备份）：
//   - 术后文本可解析、可解码为 ConfigDTO，版本号 = CurrentSchemaVersion
//   - 与节点树迁移结果（oracle）语义等价：改名落位、值不变
//   - 逐行 diff 门：变更行仅限改名键行与版本行，空行数不变
//   - 幂等：对术后文本再跑手术字节不变（白名单取自术后树）
func surgeryGates(orig, out []byte, oracle *ConfigDTO) error {
	root, err := ParseNode(out)
	if err != nil {
		return err
	}
	var got ConfigDTO
	if err := root.Decode(&got); err != nil {
		return newParseError(err)
	}
	if v := detectVersion(root); v != CurrentSchemaVersion {
		return newMigrationError(fmt.Errorf("surgery output version = %d, want %d", v, CurrentSchemaVersion))
	}
	if !reflect.DeepEqual(*oracle, got) {
		return newMigrationError(fmt.Errorf("surgery output 与节点树迁移结果语义不等价（改名缺失或值被改动）"))
	}
	if err := surgeryDiffGate(orig, out); err != nil {
		return err
	}
	renameLines, versionLine := surgeryTargets(root)
	if again := surgeryMigrate(out, renameLines, versionLine); !bytes.Equal(again, out) {
		return newMigrationError(fmt.Errorf("surgery 不幂等：对术后文本再跑一次改变了字节"))
	}
	return nil
}

// surgeryDiffGate 逐行 diff 门：orig 与 out 的变更行必须每行都匹配「改名键替换行」
// （旧键 ∈ v2KeyRenames 且仅键 token 被替换）或「版本行」（顶层版本行值改 2）两种模式之一；
// v0 配置额外允许首部插入一行 `version: 2`（且原文件不得已有顶层版本行）。
// 空行数必须相等；出现其它变更说明手术越界，返回错误。
func surgeryDiffGate(orig, out []byte) error {
	origLines := strings.Split(string(orig), "\n")
	outLines := strings.Split(string(out), "\n")

	offset := 0
	switch {
	case len(outLines) == len(origLines)+1:
		if strings.TrimSuffix(outLines[0], "\r") != "version: 2" {
			return newMigrationError(fmt.Errorf("diff 门：插入的首行 %q 不是模板风格版本行", outLines[0]))
		}
		for _, l := range origLines {
			if versionLineRe.MatchString(l) {
				return newMigrationError(fmt.Errorf("diff 门：原文件已有版本行，不允许插入版本行"))
			}
		}
		offset = 1
	case len(outLines) != len(origLines):
		return newMigrationError(fmt.Errorf("diff 门：行数改变 %d -> %d", len(origLines), len(outLines)))
	}

	for i := range origLines {
		a, b := origLines[i], outLines[i+offset]
		if a == b || isRenameLineChange(a, b) || isVersionLineChange(a, b) {
			continue
		}
		return newMigrationError(fmt.Errorf("diff 门：第 %d 行出现越界变更: %q -> %q", i+1, a, b))
	}

	blankOrig, blankOut := blankCount(orig), blankCount(out)
	if blankOrig != blankOut {
		return newMigrationError(fmt.Errorf("diff 门：空行数改变 %d -> %d", blankOrig, blankOut))
	}
	return nil
}

// isRenameLineChange 判定 a→b 为「改名键替换行」：a 的键 token ∈ v2KeyRenames，
// 且 b 等于 a 仅把该键 token 换成规范名（缩进、冒号空格、值、注释、尾随空格均不变）。
func isRenameLineChange(a, b string) bool {
	m := surgeryKeyRe.FindStringSubmatchIndex(a)
	if m == nil {
		return false
	}
	newName, ok := v2KeyRenames[a[m[4]:m[5]]]
	if !ok {
		return false
	}
	return b == a[:m[4]]+newName+a[m[5]:]
}

// isVersionLineChange 判定 a→b 为「版本行」：a 是顶层版本行；b 保留 a 的缩进/键名/
// 冒号空格（空值补空格除外），值 token 为 2，且值之后的后缀（注释/空白/行尾符）与 a 逐字一致。
func isVersionLineChange(a, b string) bool {
	ma := versionLineRe.FindStringSubmatchIndex(a)
	if ma == nil {
		return false
	}
	mb := versionLineRe.FindStringSubmatchIndex(b)
	if mb == nil {
		return false
	}
	if strings.TrimRight(a[:ma[1]], " \t") != strings.TrimRight(b[:mb[1]], " \t") {
		return false
	}
	restA, restB := a[ma[1]:], b[mb[1]:]
	endA := versionValueEnd(restA)
	suffixA := restA[endA:]
	if endA == 0 {
		// 空值补位：手术插入 "2"（注释分隔时多一个空格）
		return restB == "2"+suffixA || restB == "2 "+suffixA
	}
	return strings.HasPrefix(restB, "2") && restB[1:] == suffixA
}

// blankCount 统计空行数（空或仅空白符）。
func blankCount(data []byte) int {
	n := 0
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) == "" {
			n++
		}
	}
	return n
}
