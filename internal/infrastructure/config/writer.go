package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// AtomicWrite 以 临时文件 + fsync + 前置校验 + 备份 + rename 方式安全写入配置。
// 写失败时原配置保持可用；覆盖前会保留一份 config.yml.bak。
func AtomicWrite(path string, data []byte) error {
	return atomicWriteWithBackup(path, data, path+".bak")
}

// atomicWriteWithBackup 是 AtomicWrite 的备份路径可定制版本
// （启动迁移场景使用固定备份名 config.yml.v1.bak）。
func atomicWriteWithBackup(path string, data []byte, backup string) error {
	// 写入前校验内容可解析，拒绝用坏配置覆盖有效配置
	if _, err := Parse(data); err != nil {
		return newValidationError("config", "refusing to write unparsable config: "+err.Error())
	}

	dir := filepath.Dir(path)
	tmp := filepath.Join(dir, filepath.Base(path)+".tmp")

	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return newIOError(err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return newIOError(err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return newIOError(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return newIOError(err)
	}

	// 备份现有配置（拷贝而非 rename，保证 rename 失败时原文件仍可用）
	if _, err := os.Stat(path); err == nil {
		if err := copyFile(path, backup); err != nil {
			os.Remove(tmp)
			return newIOError(err)
		}
	}

	// 原子替换
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return newIOError(err)
	}
	return nil
}

// WriteYAML 序列化 DTO 并原子写入。
func WriteYAML(path string, dto ConfigDTO) error {
	data, err := yaml.Marshal(dto)
	if err != nil {
		return newParseError(err)
	}
	return AtomicWrite(path, data)
}

// SaveConfigContent 是网页控制台配置保存管线：解析 → 版本低于当前时沿版本链迁移
// （旧格式内容同样转为新版）→ Validate 校验 → 原子写入。
// 版本高于当前、内容损坏或校验失败均返回错误且不写盘（调用方不得静默写错格式）。
func SaveConfigContent(path string, content []byte) error {
	if report := Check(content); !report.OK() {
		return report.Err()
	}
	root, err := ParseNode(content)
	if err != nil {
		return err
	}
	if v := detectVersion(root); v > CurrentSchemaVersion {
		return newValidationError("config.version",
			fmt.Sprintf("config version %d is newer than supported version %d", v, CurrentSchemaVersion))
	}
	if err := MigrateTree(root); err != nil {
		return err
	}
	var dto ConfigDTO
	if err := root.Decode(&dto); err != nil {
		return newParseError(err)
	}
	if err := Validate(dto); err != nil {
		return err
	}
	out, err := marshalNode(root)
	if err != nil {
		return newParseError(err)
	}
	return AtomicWrite(path, out)
}

// marshalNode 以 2 空格缩进序列化节点树（与配置模板风格一致），注释随节点保留。
func marshalNode(root *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func readFile(path string) ([]byte, error) { return os.ReadFile(path) }

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
