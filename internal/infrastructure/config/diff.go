package config

import (
	"fmt"
	"strings"
)

// DiffConfig 生成 current → proposed 的逐行差异预览（统一 diff 风格，
// "--- current" / "+++ proposed" 头、@@ 行号区间、+/-/上下文 3 行）。
// 任一输入不是可解析配置时返回 error；输入超限时返回错误，避免 LCS O(n·m) 内存放大
// （DiffConfig 会接到 WebUI 1MiB 预览请求体）。
func DiffConfig(current, proposed []byte) (string, error) {
	const (
		diffMaxBytes = 512 << 10
		diffMaxLines = 2000
	)
	if len(current) > diffMaxBytes || len(proposed) > diffMaxBytes {
		return "", fmt.Errorf("diff input too large: limit %d bytes per side", diffMaxBytes)
	}
	if _, err := Parse(current); err != nil {
		return "", err
	}
	if _, err := Parse(proposed); err != nil {
		return "", err
	}
	oldLines := splitDiffLines(current)
	newLines := splitDiffLines(proposed)
	if len(oldLines) > diffMaxLines || len(newLines) > diffMaxLines {
		return "", fmt.Errorf("diff input too large: limit %d lines per side", diffMaxLines)
	}
	ops := diffLines(oldLines, newLines)

	var b strings.Builder
	b.WriteString("--- current\n+++ proposed\n")

	const context = 3
	type hunk struct{ start, end int }
	var hunks []hunk
	changed := false
	for i, op := range ops {
		if op.kind == ' ' {
			continue
		}
		changed = true
		start := i - context
		if start < 0 {
			start = 0
		}
		end := i + context + 1
		if end > len(ops) {
			end = len(ops)
		}
		if len(hunks) > 0 && start <= hunks[len(hunks)-1].end {
			if end > hunks[len(hunks)-1].end {
				hunks[len(hunks)-1].end = end
			}
			continue
		}
		hunks = append(hunks, hunk{start: start, end: end})
	}
	if !changed {
		return b.String(), nil
	}

	for _, h := range hunks {
		oldBefore, newBefore := 0, 0
		for _, op := range ops[:h.start] {
			if op.kind != '+' {
				oldBefore++
			}
			if op.kind != '-' {
				newBefore++
			}
		}
		oldCount, newCount := 0, 0
		for _, op := range ops[h.start:h.end] {
			if op.kind != '+' {
				oldCount++
			}
			if op.kind != '-' {
				newCount++
			}
		}
		oldStart, newStart := oldBefore+1, newBefore+1
		if oldCount == 0 {
			oldStart = oldBefore
		}
		if newCount == 0 {
			newStart = newBefore
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, op := range ops[h.start:h.end] {
			b.WriteByte(op.kind)
			b.WriteString(op.line)
			b.WriteByte('\n')
		}
	}
	return b.String(), nil
}

type diffOp struct {
	kind byte
	line string
}

func splitDiffLines(data []byte) []string {
	s := string(data)
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// diffLines 基于 LCS 生成逐行操作序列（kind：' ' 上下文、'-' 删除、'+' 新增）。
func diffLines(a, b []string) []diffOp {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	ops := make([]diffOp, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{kind: ' ', line: a[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			ops = append(ops, diffOp{kind: '-', line: a[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', line: b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{kind: '-', line: a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{kind: '+', line: b[j]})
	}
	return ops
}
