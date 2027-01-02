package handlers

import (
	"testing"

	"github.com/hoshinonyaruko/gensokyo/idmap"
)

// isolateHandlerIDMap 为依赖「idmap 无映射」前提的测试提供独立空库：
// 关闭上一用例可能留下的全局 bbolt 句柄，切到全新临时目录，并在测试结束关库释放锁。
func isolateHandlerIDMap(t *testing.T) {
	t.Helper()
	idmap.CloseDB()
	t.Chdir(t.TempDir())
	t.Cleanup(idmap.CloseDB)
}
