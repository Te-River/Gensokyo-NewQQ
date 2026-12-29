package echo

import (
	"sync"
	"testing"
	"time"
)

// webui_snapshot_test.go — echo 快照访问器测试（架构契约 §4.3）。
// echo_test.go 会留下 seq/refidx 残留条目，故铺数据前重置全局保证确定性；
// 测试结束再重置，避免污染后续测试（串行执行，禁用 t.Parallel）。

func resetEchoGlobalsForSnapshot() {
	globalSyncMapMsgid = sync.Map{}
	globalReverseMapMsgid = sync.Map{}
	globalRefIdxMap = sync.Map{}
	globalInt64ToIntMapping = &Int64ToIntMapping{mapping: sync.Map{}}
	globalStringToIntMappingSeq = &StringToIntMappingSeq{mapping: sync.Map{}}
	globalEchoMapping = &EchoMapping{
		msgTypeMapping: sync.Map{},
		msgIDMapping:   sync.Map{},
		eventIDMapping: sync.Map{},
	}
	instance = nil
	once = sync.Once{}
}

func TestListEchoCategoryCachePagination(t *testing.T) {
	resetEchoGlobalsForSnapshot()
	defer resetEchoGlobalsForSnapshot()

	globalSyncMapMsgid.Store("realID-b", int64(200002))
	globalSyncMapMsgid.Store("realID-a", int64(100001))
	globalSyncMapMsgid.Store("realID-c", int64(300003))

	rows, total, err := ListEchoCategory("cache", "", 1, 2)
	if err != nil || total != 3 {
		t.Fatalf("page1: total=%d err=%v, want 3/nil", total, err)
	}
	if len(rows) != 2 || rows[0].Key != "realID-a" || rows[1].Key != "realID-b" {
		t.Fatalf("page1 rows = %+v, want key 升序 [realID-a, realID-b]", rows)
	}
	if rows[0].Value != "100001" {
		t.Errorf("page1 首行 value = %q, want \"100001\"", rows[0].Value)
	}

	rows, total, err = ListEchoCategory("cache", "", 2, 2)
	if err != nil || total != 3 || len(rows) != 1 || rows[0].Key != "realID-c" {
		t.Fatalf("page2: rows=%+v total=%d err=%v, want [realID-c]/3/nil", rows, total, err)
	}
}

func TestListEchoCategoryLazyLatestRecord(t *testing.T) {
	resetEchoGlobalsForSnapshot()
	defer resetEchoGlobalsForSnapshot()

	t1 := time.Now().Add(-2 * time.Minute)
	t2 := time.Now()
	AddLazyMessageId("groupA", "msg-old", t1)
	AddLazyMessageId("groupA", "msg-new", t2)
	AddLazyMessageIdv2("groupB", "userX", "msg-b", t2)

	rows, total, err := ListEchoCategory("lazy", "", 1, 50)
	if err != nil || total != 2 {
		t.Fatalf("total=%d err=%v, want 2/nil", total, err)
	}
	// key 升序：groupA < groupB.userX
	if rows[0].Key != "groupA" || rows[0].Value != "msg-new" {
		t.Errorf("groupA 行 = %+v, want 最新一条 msg-new", rows[0])
	}
	if rows[0].Timestamp != t2.Unix() {
		t.Errorf("groupA timestamp = %d, want %d", rows[0].Timestamp, t2.Unix())
	}
	if rows[1].Key != "groupB.userX" || rows[1].Value != "msg-b" {
		t.Errorf("groupB 行 = %+v, want groupB.userX/msg-b", rows[1])
	}
}

func TestListEchoCategoryCounterPrefixes(t *testing.T) {
	resetEchoGlobalsForSnapshot()
	defer resetEchoGlobalsForSnapshot()

	AddMapping(42, 7)
	AddMappingSeq("k1", 3)

	rows, total, err := ListEchoCategory("counter", "", 1, 50)
	if err != nil || total != 2 {
		t.Fatalf("total=%d err=%v, want 2/nil", total, err)
	}
	// 升序："recursion:42" < "seq:k1"
	if rows[0].Key != "recursion:42" || rows[0].Value != "7" || rows[1].Key != "seq:k1" || rows[1].Value != "3" {
		t.Fatalf("rows = %+v, want [recursion:42→7, seq:k1→3]", rows)
	}
}

func TestListEchoCategoryRoutingMerged(t *testing.T) {
	resetEchoGlobalsForSnapshot()
	defer resetEchoGlobalsForSnapshot()

	AddMsgType("app", 1, "group")
	AddMsgIDv3("app", "s1", "msgID-1")
	AddEvnetID("app", 2, "eventID-2")

	rows, total, err := ListEchoCategory("routing", "", 1, 50)
	if err != nil || total != 3 {
		t.Fatalf("total=%d err=%v, want 3/nil", total, err)
	}
	// 来源前缀 + 键升序：eventID: < msgID: < msgType:
	keys := []string{rows[0].Key, rows[1].Key, rows[2].Key}
	if keys[0] != "eventID:app_2" || keys[1] != "msgID:app_s1" || keys[2] != "msgType:app_1" {
		t.Fatalf("routing keys = %v, want [eventID:app_2 msgID:app_s1 msgType:app_1]", keys)
	}
	if rows[0].Value != "eventID-2" || rows[1].Value != "msgID-1" || rows[2].Value != "group" {
		t.Errorf("routing values = [%s %s %s], want [eventID-2 msgID-1 group]", rows[0].Value, rows[1].Value, rows[2].Value)
	}
}

func TestListEchoCategoryRoutingKeyUniqueness(t *testing.T) {
	resetEchoGlobalsForSnapshot()
	defer resetEchoGlobalsForSnapshot()

	// 同一原始键 app_2 同时存在于 msgType 与 eventID：加前缀后两行必须可区分
	AddMsgType("app", 2, "group")
	AddEvnetID("app", 2, "eventID-2")

	rows, total, err := ListEchoCategory("routing", "", 1, 50)
	if err != nil || total != 2 {
		t.Fatalf("total=%d err=%v, want 2/nil", total, err)
	}
	if rows[0].Key != "eventID:app_2" || rows[0].Value != "eventID-2" ||
		rows[1].Key != "msgType:app_2" || rows[1].Value != "group" {
		t.Fatalf("routing rows = %+v, want [eventID:app_2→eventID-2, msgType:app_2→group]", rows)
	}
}

func TestListEchoCategoryRefidx(t *testing.T) {
	resetEchoGlobalsForSnapshot()
	defer resetEchoGlobalsForSnapshot()

	StoreRefIdx("msg-1", "REFIDX-x")
	rows, total, err := ListEchoCategory("refidx", "", 1, 50)
	if err != nil || total != 1 || rows[0].Key != "msg-1" || rows[0].Value != "REFIDX-x" {
		t.Fatalf("rows=%+v total=%d err=%v, want [msg-1→REFIDX-x]/1/nil", rows, total, err)
	}
}

func TestListEchoCategoryUnknownAndOverflow(t *testing.T) {
	resetEchoGlobalsForSnapshot()
	defer resetEchoGlobalsForSnapshot()

	if _, _, err := ListEchoCategory("bogus", "", 1, 50); err == nil {
		t.Fatal("未知类别应返回错误")
	}

	globalSyncMapMsgid.Store("realID-a", int64(100001))
	globalSyncMapMsgid.Store("realID-b", int64(100002))
	globalSyncMapMsgid.Store("realID-c", int64(100003))
	globalSyncMapMsgid.Store("realID-d", int64(100004))
	globalSyncMapMsgid.Store("realID-e", int64(100005))
	// 超范围 page（含乘法溢出）：空 rows + 正确 total
	rows, total, err := ListEchoCategory("cache", "", 1<<62, 50)
	if err != nil || total != 5 || len(rows) != 0 {
		t.Fatalf("溢出 page: rows=%+v total=%d err=%v, want []/5/nil", rows, total, err)
	}
	// 回绕 page：(page-1)*size = 2^64+4 回绕为 4，无预检会误返 rows[4:5]
	rows, total, err = ListEchoCategory("cache", "", 4611686018427387906, 4)
	if err != nil || total != 5 || len(rows) != 0 {
		t.Fatalf("回绕 page: rows=%+v total=%d err=%v, want []/5/nil", rows, total, err)
	}
}

func TestListEchoCategoryQueryFilter(t *testing.T) {
	resetEchoGlobalsForSnapshot()
	defer resetEchoGlobalsForSnapshot()

	globalSyncMapMsgid.Store("realID-a", int64(100001))
	globalSyncMapMsgid.Store("realID-b", int64(200002))
	globalSyncMapMsgid.Store("GroupX", int64(300003))

	// 空 q → 不过滤
	if _, total, err := ListEchoCategory("cache", "", 1, 50); err != nil || total != 3 {
		t.Fatalf("空 q: total=%d err=%v, want 3/nil", total, err)
	}
	// key 不区分大小写子串匹配
	rows, total, err := ListEchoCategory("cache", "realid-a", 1, 50)
	if err != nil || total != 1 || len(rows) != 1 || rows[0].Key != "realID-a" {
		t.Fatalf("q=realid-a: rows=%+v total=%d err=%v, want [realID-a]/1/nil", rows, total, err)
	}
	// value 子串匹配
	rows, total, err = ListEchoCategory("cache", "200002", 1, 50)
	if err != nil || total != 1 || len(rows) != 1 || rows[0].Key != "realID-b" {
		t.Fatalf("q=200002: rows=%+v total=%d err=%v, want [realID-b]/1/nil", rows, total, err)
	}
	// 无命中 → 空 rows + total=0（total 为过滤后计数）
	rows, total, err = ListEchoCategory("cache", "nosuch", 1, 50)
	if err != nil || total != 0 || len(rows) != 0 {
		t.Fatalf("q=nosuch: rows=%+v total=%d err=%v, want []/0/nil", rows, total, err)
	}
	// 过滤集上分页仍生效
	rows, total, err = ListEchoCategory("cache", "realid", 1, 1)
	if err != nil || total != 2 || len(rows) != 1 || rows[0].Key != "realID-a" {
		t.Fatalf("q=realid page=1 size=1: rows=%+v total=%d err=%v, want [realID-a]/2/nil", rows, total, err)
	}
}
