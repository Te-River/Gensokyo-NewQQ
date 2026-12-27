package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hoshinonyaruko/gensokyo/dblocation"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"go.etcd.io/bbolt"
)

// message_history.go — WebUI 消息台持久会话历史（收发记录）。
// 存储：bbolt（文件 message_history.db，路径经 dblocation.Resolve），bucket 按
// target_type:target 存 JSON 环，每联系人只保留最近 messageHistoryRingCap 条，重启不丢。
// 写入：发送成功（messages.go）记 out；入站 c2c/group 文本消息经 Processor 入站桥只读旁路记 in。
// 读取：GET /webui/api/{uin}/messages/history（只读、ts 升序）。

const (
	// MessageHistoryDBName 是消息台会话历史数据库文件名（登记于 dblocation 注册表）。
	MessageHistoryDBName = "message_history.db"
	// messageHistoryBucket 是 bbolt 桶名。
	messageHistoryBucket = "messages"
	// messageHistoryRingCap 是每联系人保留的最近消息条数（环容量）。
	messageHistoryRingCap = 200
	// messageHistoryDefaultLimit 是查询端点默认返回条数。
	messageHistoryDefaultLimit = 100
	// messageHistoryMaxLimit 是查询端点 limit 上限（超过静默 clamp）。
	messageHistoryMaxLimit = 200
)

const (
	directionIn  = "in"
	directionOut = "out"
)

var (
	historyDB *bbolt.DB
	// errMessageHistoryUnavailable 表示会话历史库未初始化（或已关闭）。
	errMessageHistoryUnavailable = errors.New("message history store unavailable")
)

// MessageHistoryItem 是会话历史里的单条消息记录。
type MessageHistoryItem struct {
	ID         int64  `json:"id"`
	Ts         int64  `json:"ts"`        // 毫秒时间戳
	Direction  string `json:"direction"` // in=收到 / out=发出
	Content    string `json:"content"`
	TargetType string `json:"target_type"` // c2c / group
	Target     string `json:"target"`      // 真实 OpenID
}

// InitializeMessageHistoryDB 打开会话历史库并建桶；启动时在服务可用前调用一次。
func InitializeMessageHistoryDB() {
	db, err := bbolt.Open(dblocation.Resolve(MessageHistoryDBName), 0600, &bbolt.Options{Timeout: 30 * time.Second})
	if err != nil {
		log.Fatalf("Error opening message history DB: %v", err)
	}
	if err := db.Update(func(tx *bbolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists([]byte(messageHistoryBucket))
		return err
	}); err != nil {
		db.Close()
		log.Fatalf("Error creating message history bucket: %v", err)
	}
	historyDB = db
}

// CloseMessageHistoryDB 关闭会话历史库（进程退出/测试重开）。
func CloseMessageHistoryDB() {
	if historyDB != nil {
		historyDB.Close()
		historyDB = nil
	}
}

// RecordInboundMessage 记录一条入站消息（direction=in）；target 为真实 OpenID。
// ts 为调用方在接收线程取得的毫秒时间戳（入站旁路异步落库，ts 不能在 goroutine 里取，
// 否则调度倒序会让同毫秒事件乱序）；供 Processor 入站桥旁路调用，库未初始化时返回
// errMessageHistoryUnavailable。
func RecordInboundMessage(targetType, target, content string, ts int64) error {
	return appendMessage(directionIn, targetType, target, content, ts)
}

// RecordOutboundMessage 记录一条发送成功的出站消息（direction=out）；target 为真实 OpenID。
func RecordOutboundMessage(targetType, target, content string) error {
	return appendMessage(directionOut, targetType, target, content, time.Now().UnixMilli())
}

// appendMessage 把一条记录追加进 target_type:target 的会话环并裁剪到最近 messageHistoryRingCap 条。
// id 为联系人桶内自增序号（裁剪后仍单调递增，供前端作列表 key）。
func appendMessage(direction, targetType, target, content string, ts int64) error {
	if historyDB == nil {
		return errMessageHistoryUnavailable
	}
	if target == "" || content == "" {
		return nil
	}
	key := targetType + ":" + target
	return historyDB.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(messageHistoryBucket))
		if b == nil {
			return fmt.Errorf("bucket %s not found", messageHistoryBucket)
		}
		var items []MessageHistoryItem
		if raw := b.Get([]byte(key)); raw != nil {
			if err := json.Unmarshal(raw, &items); err != nil {
				// 损坏的旧值丢弃重建，不阻断新消息落库
				mylog.Printf("webui: 会话历史 %s 解析失败，重建: %v", key, err)
				items = nil
			}
		}
		var nextID int64 = 1
		if n := len(items); n > 0 {
			nextID = items[n-1].ID + 1
		}
		items = append(items, MessageHistoryItem{
			ID:         nextID,
			Ts:         ts,
			Direction:  direction,
			Content:    content,
			TargetType: targetType,
			Target:     target,
		})
		if len(items) > messageHistoryRingCap {
			items = items[len(items)-messageHistoryRingCap:]
		}
		raw, err := json.Marshal(items)
		if err != nil {
			return err
		}
		return b.Put([]byte(key), raw)
	})
}

// readMessageHistory 读取联系人会话历史：返回最近 limit 条（ts 升序，旧→新）与该联系人环内总条数。
func readMessageHistory(targetType, target string, limit int) ([]MessageHistoryItem, int, error) {
	if historyDB == nil {
		return nil, 0, errMessageHistoryUnavailable
	}
	key := targetType + ":" + target
	var all []MessageHistoryItem
	err := historyDB.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(messageHistoryBucket))
		if b == nil {
			return fmt.Errorf("bucket %s not found", messageHistoryBucket)
		}
		if raw := b.Get([]byte(key)); raw != nil {
			all = decodeHistoryItems(key, raw)
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	total := len(all)
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	if all == nil {
		all = []MessageHistoryItem{}
	}
	return all, total, nil
}

// decodeHistoryItems 宽容解析联系人环 JSON：外层数组损坏按空环处理，单条损坏跳过该条，
// 其余照常返回（与写侧 appendMessage 损坏重建同口径，读接口不因坏数据回 503）。
func decodeHistoryItems(key string, raw []byte) []MessageHistoryItem {
	var raws []json.RawMessage
	if err := json.Unmarshal(raw, &raws); err != nil {
		mylog.Printf("webui: 会话历史 %s 解析失败，按空历史处理: %v", key, err)
		return nil
	}
	items := make([]MessageHistoryItem, 0, len(raws))
	for i, r := range raws {
		var item MessageHistoryItem
		if err := json.Unmarshal(r, &item); err != nil {
			mylog.Printf("webui: 会话历史 %s 第 %d 条损坏，已跳过: %v", key, i, err)
			continue
		}
		items = append(items, item)
	}
	return items
}

// canonicalHistoryTarget 把纯数字虚拟 ID 反查为 OpenID（与 POST messages 同口径）：
// 收发落键统一用 OpenID，前端以 OpenID 或虚拟 ID 查询都命中同一会话；反查失败原样返回。
func canonicalHistoryTarget(target string) string {
	if isAllDigits(target) {
		if resolved, err := idmap.RetrieveRowByIDv2(target); err == nil && resolved != "" {
			return resolved
		}
	}
	return target
}

// HandleMessageHistory GET /webui/api/{uin}/messages/history?target_type=&target=&limit=
// 返回某联系人的会话历史（只读、ts 升序）：data.items 为最近 limit 条（默认 100、上限 200，
// 超过静默 clamp），data.total 为该联系人环内总条数（≤200）。
func HandleMessageHistory(c *gin.Context) {
	defer recoverJSON500(c)

	targetType := c.Query("target_type")
	switch targetType {
	case "c2c", "group":
	default:
		writeJSONError(c, http.StatusBadRequest, "target_type must be c2c or group")
		return
	}
	target := strings.TrimSpace(c.Query("target"))
	if target == "" {
		writeJSONError(c, http.StatusBadRequest, "target is required")
		return
	}
	limit := messageHistoryDefaultLimit
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeJSONError(c, http.StatusBadRequest, "invalid limit")
			return
		}
		limit = n
	}
	if limit > messageHistoryMaxLimit {
		limit = messageHistoryMaxLimit
	}

	items, total, err := readMessageHistory(targetType, canonicalHistoryTarget(target), limit)
	if err != nil {
		writeJSONError(c, http.StatusServiceUnavailable, "message history store unavailable")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"code":    0,
		"message": "ok",
		"data":    gin.H{"items": items, "total": total},
	})
}
