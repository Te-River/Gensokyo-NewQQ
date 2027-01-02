package echo

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// webui_snapshot.go — WebUI 数据页的 echo 内存缓存只读快照访问器（架构契约 §4.3）。
// 全部为 sync.Map Range 只读遍历 + key 升序稳定分页；不对任何缓存做写入；
// 各类别均为内存缓存，重启即清空。

// EchoRow 是 echo 缓存快照的单行只读记录。Timestamp 为 unix 秒（无时间戳的类别为 0），
// Usage 为使用次数（仅 lazy 类别有意义，其余为 0）。
type EchoRow struct {
	Key       string
	Value     string
	Timestamp int64
	Usage     int64
}

// ListEchoCategory 返回指定类别的全部行，按 key 升序稳定分页；q 对 key/value 做不区分
// 大小写子串匹配（q 须已小写化），空 q 不过滤；total 为过滤后的行数。
// 类别语义（均为内存缓存，重启清空）：
//   - cache:   消息 ID 缓存 globalSyncMapMsgid（realID → 虚拟 int64）
//   - lazy:    被动回复消息缓存 messageStore（组键 → 最新一条 messageRecord）
//   - refidx:  回复引用索引 globalRefIdxMap（msgID → refIDX）
//   - counter: 递归计数（key 前缀 recursion:）+ 序列计数（key 前缀 seq:）
//   - routing: msgType/msgID/eventID 路由映射（三 map 合并，键加来源前缀 msgType:/msgID:/eventID: 防同名冲突）
//
// 未知类别返回错误；page/size 的合法性由调用方保证（webui handler 先行 400 校验）。
func ListEchoCategory(category, q string, page, size int) ([]EchoRow, int, error) {
	var all []EchoRow
	switch category {
	case "cache":
		globalSyncMapMsgid.Range(func(k, v any) bool {
			realID, ok1 := k.(string)
			virtualID, ok2 := v.(int64)
			if ok1 && ok2 {
				all = append(all, EchoRow{Key: realID, Value: strconv.FormatInt(virtualID, 10)})
			}
			return true
		})
	case "lazy":
		store := initInstance()
		store.records.Range(func(k, v any) bool {
			key, ok1 := k.(string)
			records, ok2 := v.([]messageRecord)
			if !ok1 || !ok2 || len(records) == 0 {
				return true
			}
			// 同一组键多条记录时取最新一条（时间相同以后写入者为准）
			latest := records[0]
			for _, r := range records[1:] {
				if !r.timestamp.Before(latest.timestamp) {
					latest = r
				}
			}
			all = append(all, EchoRow{
				Key:       key,
				Value:     latest.messageID,
				Timestamp: latest.timestamp.Unix(),
				Usage:     int64(latest.usageCount),
			})
			return true
		})
	case "refidx":
		globalRefIdxMap.Range(func(k, v any) bool {
			msgID, ok1 := k.(string)
			refIDX, ok2 := v.(string)
			if ok1 && ok2 {
				all = append(all, EchoRow{Key: msgID, Value: refIDX})
			}
			return true
		})
	case "counter":
		globalInt64ToIntMapping.mapping.Range(func(k, v any) bool {
			id, ok1 := k.(int64)
			count, ok2 := v.(int)
			if ok1 && ok2 {
				all = append(all, EchoRow{Key: "recursion:" + strconv.FormatInt(id, 10), Value: strconv.Itoa(count)})
			}
			return true
		})
		globalStringToIntMappingSeq.mapping.Range(func(k, v any) bool {
			key, ok1 := k.(string)
			count, ok2 := v.(int)
			if ok1 && ok2 {
				all = append(all, EchoRow{Key: "seq:" + key, Value: strconv.Itoa(count)})
			}
			return true
		})
	case "routing":
		// 三 map 合并：键加来源前缀，防跨 map 同名键产生不可区分的行
		sources := []struct {
			prefix string
			m      *sync.Map
		}{
			{"msgType:", &globalEchoMapping.msgTypeMapping},
			{"msgID:", &globalEchoMapping.msgIDMapping},
			{"eventID:", &globalEchoMapping.eventIDMapping},
		}
		for _, s := range sources {
			s.m.Range(func(k, v any) bool {
				key, ok1 := k.(string)
				value, ok2 := v.(string)
				if ok1 && ok2 {
					all = append(all, EchoRow{Key: s.prefix + key, Value: value})
				}
				return true
			})
		}
	default:
		return nil, 0, fmt.Errorf("unknown category: %s", category)
	}

	// q 过滤：对 key/value 不区分大小写子串匹配（q 已小写化），空 q 不过滤
	if q != "" {
		filtered := all[:0]
		for _, r := range all {
			if strings.Contains(strings.ToLower(r.Key), q) || strings.Contains(strings.ToLower(r.Value), q) {
				filtered = append(filtered, r)
			}
		}
		all = filtered
	}

	sort.Slice(all, func(i, j int) bool { return all[i].Key < all[j].Key })
	total := len(all)
	// 超范围 page → 空 rows + 正确 total；乘法前预检，防 (page-1)*size 溢出回绕落入有效区间
	var start int
	if page > total/size+1 {
		start = total
	} else {
		start = (page - 1) * size
	}
	end := start + size
	if end > total {
		end = total
	}
	return all[start:end], total, nil
}
