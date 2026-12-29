package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// maxAutoBackups 自动备份保留数量上限（更旧的自动备份会被删除）。
const maxAutoBackups = 10

// BackupInfo 描述一个配置文件备份。
type BackupInfo struct {
	Name    string
	Path    string
	Size    int64
	ModTime time.Time
}

// BackupFile 复制当前配置到同目录 <name>.bak-<yyyyMMdd-HHmmss>[.n]（0600，同名追加序号），
// 并清理超过保留上限的旧自动备份。
func BackupFile(path string) (BackupInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return BackupInfo{}, newIOError(err)
	}
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	prefix := base + ".bak-" + time.Now().Format("20060102-150405")
	// 同秒序号单调递增：即使旧的 base 已被保留策略删除，也不复用更低序号。
	n := nextBackupSeq(dir, prefix)

	var (
		dst  string
		name string
		f    *os.File
	)
	for {
		candidate := prefix
		if n > 0 {
			candidate = prefix + "." + strconv.Itoa(n)
		}
		dst = filepath.Join(dir, candidate)
		f, err = os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			name = candidate
			break
		}
		if !os.IsExist(err) {
			return BackupInfo{}, newIOError(err)
		}
		n++
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(dst)
		return BackupInfo{}, newIOError(err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(dst)
		return BackupInfo{}, newIOError(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(dst)
		return BackupInfo{}, newIOError(err)
	}

	pruneAutoBackups(path, maxAutoBackups)

	fi, err := os.Stat(dst)
	if err != nil {
		return BackupInfo{}, newIOError(err)
	}
	return BackupInfo{Name: name, Path: dst, Size: fi.Size(), ModTime: fi.ModTime()}, nil
}

// ListBackups 列出同目录备份（新→旧），包含自动备份与 v1 迁移备份。
func ListBackups(path string) ([]BackupInfo, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, newIOError(err)
	}

	type backupEntry struct {
		info BackupInfo
		key  time.Time
		seq  int
	}
	var items []backupEntry
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		var (
			key     time.Time
			seq     = -1
			matched bool
		)
		if ts, s, ok := parseAutoBackupName(base, name); ok {
			matched = true
			seq = s
			if t, err := time.ParseInLocation("20060102-150405", ts, time.Local); err == nil {
				key = t
			}
		} else if name == base+".v1.bak" || name == v1BackupName {
			matched = true
		}
		if !matched {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return nil, newIOError(err)
		}
		if key.IsZero() {
			key = fi.ModTime()
		}
		items = append(items, backupEntry{
			info: BackupInfo{
				Name:    name,
				Path:    filepath.Join(dir, name),
				Size:    fi.Size(),
				ModTime: fi.ModTime(),
			},
			key: key,
			seq: seq,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if !items[i].key.Equal(items[j].key) {
			return items[i].key.After(items[j].key)
		}
		if items[i].seq != items[j].seq {
			return items[i].seq > items[j].seq
		}
		return items[i].info.Name > items[j].info.Name
	})

	backups := make([]BackupInfo, len(items))
	for i := range items {
		backups[i] = items[i].info
	}
	return backups, nil
}

// RestoreBackup 从 ListBackups 列出的备份恢复配置：
// 备份名只允许列表中的 Name（拒绝路径分隔符/..）；先校验备份内容（解析+迁移树+Validate），
// 失败不写盘；恢复前先备份当前配置；原子写入（临时文件+rename，0600）。
func RestoreBackup(path, backupName string) error {
	if backupName == "" || backupName != filepath.Base(backupName) ||
		strings.ContainsAny(backupName, `/\`) ||
		backupName == "." || backupName == ".." {
		return newValidationError("backup", fmt.Sprintf("非法备份名 %q", backupName))
	}
	backups, err := ListBackups(path)
	if err != nil {
		return err
	}
	var src *BackupInfo
	for i := range backups {
		if backups[i].Name == backupName {
			src = &backups[i]
			break
		}
	}
	if src == nil {
		return newValidationError("backup", fmt.Sprintf("备份 %q 不存在", backupName))
	}

	data, err := os.ReadFile(src.Path)
	if err != nil {
		return newIOError(err)
	}
	if _, err := BuildSnapshot(data); err != nil {
		return err
	}

	if _, err := os.Stat(path); err == nil {
		if _, err := BackupFile(path); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return newIOError(err)
	}
	return writeAtomicNoBackup(path, data)
}

// nextBackupSeq 返回同一时间戳前缀下下一个可用序号（0 表示无后缀）。
func nextBackupSeq(dir, prefix string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	next := 0
	for _, e := range entries {
		name := e.Name()
		if name == prefix {
			if next < 1 {
				next = 1
			}
			continue
		}
		if !strings.HasPrefix(name, prefix+".") {
			continue
		}
		if s, err := strconv.Atoi(strings.TrimPrefix(name, prefix+".")); err == nil && s >= next {
			next = s + 1
		}
	}
	return next
}

// parseAutoBackupName 解析 <base>.bak-<yyyyMMdd-HHmmss>[.n]。
func parseAutoBackupName(base, name string) (ts string, seq int, ok bool) {
	rest := strings.TrimPrefix(name, base+".bak-")
	if rest == name {
		return "", 0, false
	}
	ts = rest
	if idx := strings.IndexByte(rest, '.'); idx >= 0 {
		ts = rest[:idx]
		n, err := strconv.Atoi(rest[idx+1:])
		if err != nil || n <= 0 {
			return "", 0, false
		}
		seq = n
	}
	if _, err := time.Parse("20060102-150405", ts); err != nil {
		return "", 0, false
	}
	return ts, seq, true
}

// pruneAutoBackups 只淘汰自动备份，保留最近 keep 个。
func pruneAutoBackups(path string, keep int) {
	backups, err := ListBackups(path)
	if err != nil {
		return
	}
	base := filepath.Base(path)
	kept := 0
	for _, b := range backups {
		if _, _, ok := parseAutoBackupName(base, b.Name); !ok {
			continue
		}
		kept++
		if kept > keep {
			_ = os.Remove(b.Path)
		}
	}
}

// writeAtomicNoBackup 以临时文件 + fsync + rename 原子写入（0600）。
func writeAtomicNoBackup(path string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(path), filepath.Base(path)+".restore.tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return newIOError(err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return newIOError(err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return newIOError(err)
	}
	if err := f.Close(); err != nil {
		return newIOError(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return newIOError(err)
	}
	cleanup = false
	return nil
}
