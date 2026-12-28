package idmap

import (
	"encoding/binary"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"go.etcd.io/bbolt"
)

// openFastpathDBs 用独立临时库替换进程级 identityDB/msgDB（initNewDBs 的 sync.Once
// 已被同包其它用例消耗，不能靠再初始化换目录），测试结束关闭并还原全局句柄。
// 先 chdir 到临时目录再触发一次性初始化，避免在工作目录留下 idmap 库文件。
func openFastpathDBs(tb testing.TB) {
	tb.Helper()
	tb.Chdir(tb.TempDir())

	preIdentity, preMsg := identityDB, msgDB
	initNewDBs()
	openedByUs := preIdentity == nil && preMsg == nil && (identityDB != nil || msgDB != nil)

	origDB, origIdentity, origMsg := db, identityDB, msgDB
	tb.Cleanup(func() {
		for _, h := range []*bbolt.DB{identityDB, msgDB} {
			if h != nil {
				_ = h.Close()
			}
		}
		if openedByUs {
			for _, h := range []*bbolt.DB{origIdentity, origMsg} {
				if h != nil {
					_ = h.Close()
				}
			}
		}
		db, identityDB, msgDB = origDB, origIdentity, origMsg
	})

	idb, err := bbolt.Open(filepath.Join(tb.TempDir(), "identity.db"), 0600, nil)
	if err != nil {
		tb.Fatalf("打开临时 identity 库失败: %v", err)
	}
	mdb, err := bbolt.Open(filepath.Join(tb.TempDir(), "msg.db"), 0600, nil)
	if err != nil {
		_ = idb.Close()
		tb.Fatalf("打开临时 msg 库失败: %v", err)
	}
	for _, d := range []struct {
		db     *bbolt.DB
		bucket string
	}{
		{idb, IdentityBucketName},
		{mdb, MsgBucketName},
	} {
		if err := d.db.Update(func(tx *bbolt.Tx) error {
			_, err := tx.CreateBucketIfNotExists([]byte(d.bucket))
			return err
		}); err != nil {
			tb.Fatalf("创建桶 %s 失败: %v", d.bucket, err)
		}
	}

	db, identityDB, msgDB = nil, idb, mdb
}

func putRawKV(t *testing.T, target *bbolt.DB, bucket, key string, value []byte) {
	t.Helper()
	if err := target.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket([]byte(bucket)).Put([]byte(key), value)
	}); err != nil {
		t.Fatalf("写入 %s/%s 失败: %v", bucket, key, err)
	}
}

func uint64Bytes(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}

func TestStoreIdentityRepeatedReturnsSameID(t *testing.T) {
	openFastpathDBs(t)

	const userOpenID = "OPENID_USER_FASTPATH_000000000001"
	first, err := StoreUserID(userOpenID)
	if err != nil || first == 0 {
		t.Fatalf("StoreUserID 首次 = (%d, %v), want 非零 ID", first, err)
	}
	second, err := StoreUserID(userOpenID)
	if err != nil || second != first {
		t.Fatalf("StoreUserID 重复 = (%d, %v), want (%d, nil)", second, err, first)
	}
	gotUser, err := RetrieveUserID(strconv.FormatInt(first, 10))
	if err != nil || gotUser != userOpenID {
		t.Fatalf("RetrieveUserID(%d) = (%q, %v), want %q", first, gotUser, err, userOpenID)
	}

	const groupOpenID = "OPENID_GROUP_FASTPATH_00000000001"
	gFirst, err := StoreGroupID(groupOpenID)
	if err != nil || gFirst == 0 {
		t.Fatalf("StoreGroupID 首次 = (%d, %v), want 非零 ID", gFirst, err)
	}
	gSecond, err := StoreGroupID(groupOpenID)
	if err != nil || gSecond != gFirst {
		t.Fatalf("StoreGroupID 重复 = (%d, %v), want (%d, nil)", gSecond, err, gFirst)
	}
	gotGroup, err := RetrieveGroupID(strconv.FormatInt(gFirst, 10))
	if err != nil || gotGroup != groupOpenID {
		t.Fatalf("RetrieveGroupID(%d) = (%q, %v), want %q", gFirst, gotGroup, err, groupOpenID)
	}

	const realMsgID = "MSG_FASTPATH_000000000000000000000001"
	mFirst, err := StoreMsgID(realMsgID)
	if err != nil || mFirst == 0 {
		t.Fatalf("StoreMsgID 首次 = (%d, %v), want 非零 ID", mFirst, err)
	}
	mSecond, err := StoreMsgID(realMsgID)
	if err != nil || mSecond != mFirst {
		t.Fatalf("StoreMsgID 重复 = (%d, %v), want (%d, nil)", mSecond, err, mFirst)
	}
}

// 虚拟 ID=0 是解绑残留：即便有正向映射也必须重新分配，不能走快路径返回 0。
func TestStoreIdentityZeroResidueReallocates(t *testing.T) {
	openFastpathDBs(t)

	const openID = "OPENID_ZERO_RESIDUE_00000000001"
	key := uinKey(openID)
	putRawKV(t, identityDB, IdentityBucketName, key, uint64Bytes(0))
	putRawKV(t, identityDB, IdentityBucketName, uinRowKey("0"), []byte(key))
	putRawKV(t, identityDB, IdentityBucketName, IdentityCounterKey, uint64Bytes(5))

	got, err := StoreUserID(openID)
	if err != nil {
		t.Fatalf("StoreUserID 残留路径: %v", err)
	}
	if got == 0 {
		t.Fatal("虚拟 ID=0 残留应重新分配非零 ID")
	}
	if real, err := RetrieveUserID(strconv.FormatInt(got, 10)); err != nil || real != openID {
		t.Fatalf("RetrieveUserID(%d) = (%q, %v), want %q", got, real, err, openID)
	}
	if _, err := RetrieveUserID("0"); err == nil {
		t.Fatal("残留 row-0 逆向映射应被清理")
	}
}

func TestStoreIdentityConcurrentSameOpenID(t *testing.T) {
	openFastpathDBs(t)

	const openID = "OPENID_CONCURRENT_FASTPATH_000001"
	const workers = 16
	results := make([]int64, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = StoreUserID(openID)
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d err: %v", i, errs[i])
		}
		if results[i] != results[0] || results[i] == 0 {
			t.Fatalf("并发结果不一致: [%d]=%d, want %d", i, results[i], results[0])
		}
	}
	if real, err := RetrieveUserID(strconv.FormatInt(results[0], 10)); err != nil || real != openID {
		t.Fatalf("RetrieveUserID(%d) = (%q, %v), want %q", results[0], real, err, openID)
	}
}

func BenchmarkStoreIdentityExisting(b *testing.B) {
	openFastpathDBs(b)

	const openID = "OPENID_BENCH_EXISTING_000000000001"
	id, err := StoreUserID(openID)
	if err != nil {
		b.Fatalf("预热 StoreUserID: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := StoreUserID(openID)
		if err != nil || got != id {
			b.Fatalf("StoreUserID = (%d, %v), want (%d, nil)", got, err, id)
		}
	}
}
