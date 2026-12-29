package structs

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// settingsFormLeafKeys 把 Settings 的 yaml 键递归展平为图形表单使用的 dot 路径：
// 嵌套 struct 展平（如 cos.secret_id）；空 struct（ukaka 等）与切片按叶子键处理，
// 切片元素字段（visual_prefixs 的 prefix / white_list / no_white_response）由对象列表控件负责。
func settingsFormLeafKeys(t reflect.Type) []string {
	var out []string
	var walk func(rt reflect.Type, prefix string)
	walk = func(rt reflect.Type, prefix string) {
		for i := 0; i < rt.NumField(); i++ {
			field := rt.Field(i)
			tag := field.Tag.Get("yaml")
			if tag == "" || tag == "-" {
				continue
			}
			name := strings.Split(tag, ",")[0]
			if name == "" {
				continue
			}
			path := name
			if prefix != "" {
				path = prefix + "." + name
			}
			ft := field.Type
			for ft.Kind() == reflect.Ptr {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && hasYAMLFields(ft) {
				walk(ft, path)
				continue
			}
			out = append(out, path)
		}
	}
	walk(t, "")
	sort.Strings(out)
	return out
}

func hasYAMLFields(t reflect.Type) bool {
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("yaml")
		if tag != "" && tag != "-" {
			return true
		}
	}
	return false
}

func TestConfigFormCoversSettingsKeys(t *testing.T) {
	required := settingsFormLeafKeys(reflect.TypeOf(Settings{}))

	src, err := os.ReadFile(filepath.Join("..", "webui", "dist", "js", "components", "config-form.js"))
	if err != nil {
		t.Fatalf("read config-form.js: %v", err)
	}
	text := string(src)
	start := strings.Index(text, "const GROUPS = [")
	if start == -1 {
		t.Fatal("config-form.js 里找不到 const GROUPS = [")
	}
	endRel := strings.Index(text[start:], "\n];")
	if endRel == -1 {
		t.Fatal("config-form.js 里找不到 GROUPS 的结束 ]")
	}
	groupsText := text[start : start+endRel]

	re := regexp.MustCompile(`\{\s*key:\s*'([a-z0-9_.]+)'`)
	seen := map[string]int{}
	var covered []string
	for _, m := range re.FindAllStringSubmatch(groupsText, -1) {
		key := m[1]
		seen[key]++
		if seen[key] == 1 {
			covered = append(covered, key)
		}
	}

	requiredSet := map[string]bool{}
	for _, k := range required {
		requiredSet[k] = true
	}

	var missing []string
	for _, k := range required {
		if seen[k] == 0 {
			missing = append(missing, k)
		}
	}
	var unknown []string
	for k := range seen {
		if !requiredSet[k] {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	var dupes []string
	for k, n := range seen {
		if n > 1 {
			dupes = append(dupes, k)
		}
	}
	sort.Strings(dupes)

	if len(missing) > 0 || len(unknown) > 0 || len(dupes) > 0 {
		t.Fatalf("图形配置表单与 Settings 漂移：Settings 叶子键 %d 个，GROUPS 覆盖 %d 个；缺失 %d: %s；多余 %d: %s；重复 %d: %s",
			len(required), len(covered), len(missing), strings.Join(missing, ", "),
			len(unknown), strings.Join(unknown, ", "), len(dupes), strings.Join(dupes, ", "))
	}
	t.Logf("Settings 叶子键 %d 个，GROUPS 覆盖 %d 个，0 缺失", len(required), len(covered))
}
