package idmap

import (
  "bytes"
  "context"
  "crypto/hmac"
  "crypto/md5"
  "crypto/sha256"
  "encoding/binary"
  "encoding/hex"
  "encoding/json"
  "errors"
  "fmt"
  "io"
  "log"
  "net/http"
  "net/url"
  "os"
  "sort"
  "strconv"
  "strings"
  "sync"
  "time"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/dblocation"
	ididentity "github.com/hoshinonyaruko/gensokyo/internal/domain/identity"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	proto "github.com/hoshinonyaruko/gensokyo/proto"
	"github.com/hoshinonyaruko/gensokyo/structs"
	"go.etcd.io/bbolt"
)

var (
	GrpcClient proto.IDMapServiceClient // 全局的 gRPC 客户端
)

var (
  // 用于存储临时指令的全局变量
  TemporaryCommands []string
  // 用于保证线程安全的互斥锁
  MutexT sync.Mutex
 )

// buildGetIDURL 构建带 HMAC 认证和 timestamp 的 /getid URL
// 当 lotus_password 配置为空时，不添加 token 和 timestamp 参数（兼容旧行为）
func buildGetIDURL(baseURL string, params map[string]string) string {
 password := config.GetLotusPassword()
 if password == "" {
  // 无密码时，直接返回 baseURL + 参数
  values := url.Values{}
  for k, v := range params {
   values.Add(k, v)
  }
  return baseURL + "?" + values.Encode()
 }

 // 构建 query 参数，包含 timestamp
 values := url.Values{}
 for k, v := range params {
  values.Add(k, v)
 }
 timestamp := time.Now().Unix()
 values.Add("timestamp", strconv.FormatInt(timestamp, 10))

 // 计算 HMAC-SHA256 签名
 // 签名字符串：path + "?" + sorted params (不含 token) + "&timestamp=" + timestamp
 paramKeys := make([]string, 0, len(values))
 for k := range values {
  paramKeys = append(paramKeys, k)
 }
 sort.Strings(paramKeys)

 var paramParts []string
 for _, k := range paramKeys {
  for _, v := range values[k] {
   paramParts = append(paramParts, k+"="+v)
  }
 }

 signPayload := "/getid"
 if len(paramParts) > 0 {
  signPayload += "?" + strings.Join(paramParts, "&")
 }

 mac := hmac.New(sha256.New, []byte(password))
 mac.Write([]byte(signPayload))
 token := hex.EncodeToString(mac.Sum(nil))
 values.Add("token", token)

 u, _ := url.Parse(baseURL)
 u.RawQuery = values.Encode()
 return u.String()
}

// usernameCacheItem 存储用户名及其存入时间
type usernameCacheItem struct {
	Username  string
	Timestamp time.Time
}

// usernameCache 虚拟ID → 用户名的内存缓存，10min 自动过期
var usernameCache sync.Map

// StartUsernameCacheCleanup 启动定时清理过期 username 缓存（每 5min 执行一次）
func StartUsernameCacheCleanup() {
	go func() {
		defer mylog.RecoverPanic("idmap.usernameCacheCleanup")
		for {
			time.Sleep(5 * time.Minute)
			now := time.Now()
			usernameCache.Range(func(key, value interface{}) bool {
				item := value.(usernameCacheItem)
				if now.Sub(item.Timestamp) > 10*time.Minute {
					usernameCache.Delete(key)
				}
				return true
			})
		}
	}()
}

// StoreUserName 存储虚拟ID对应的用户名
func StoreUserName(virtualID, username string) {
	usernameCache.Store(virtualID, usernameCacheItem{
		Username:  username,
		Timestamp: time.Now(),
	})
}

// GetUserName 获取虚拟ID对应的用户名，过期或不存在返回空串
func GetUserName(virtualID string) string {
	v, ok := usernameCache.Load(virtualID)
	if !ok {
		return ""
	}
	item := v.(usernameCacheItem)
	if time.Since(item.Timestamp) > 10*time.Minute {
		usernameCache.Delete(virtualID)
		return ""
	}
	return item.Username
}

const (
	DBName          = "idmap.db"
	BucketName      = "ids"
	CacheBucketName = "cache"
	ConfigBucket    = "config"
	UserInfoBucket  = "UserInfo"
	CounterKey      = "currentRow"
)

var db *bbolt.DB

var ErrKeyNotFound = errors.New("key not found")

func InitializeDB() {
	initNewDBs()
	legacyDBPath := dblocation.Resolve(DBName)
	if _, err := os.Stat(legacyDBPath); err != nil {
		if !os.IsNotExist(err) {
			log.Fatalf("Error checking legacy DB: %v", err)
		}
		db = nil
		return
	}

	var err error
	db, err = bbolt.Open(legacyDBPath, 0600, &bbolt.Options{Timeout: 30 * time.Second})
	if err != nil {
		log.Fatalf("Error opening legacy DB: %v", err)
	}
}

func DeleteBucket(bucketName string) {
	if db == nil {
		mylog.Printf("%s 不存在旧库，跳过旧 bucket 删除。", DBName)
		return
	}
	// 清空指定的bucket
	err := db.Update(func(tx *bbolt.Tx) error {
		// 获取指定的bucket
		bucket := tx.Bucket([]byte(bucketName))
		if bucket == nil {
			mylog.Printf("%s表不存在.", bucketName)
			return nil // 如果bucket不存在，直接返回nil
		}

		// 删除bucket中的所有键值对
		err := bucket.ForEach(func(k, v []byte) error {
			return bucket.Delete(k)
		})
		if err != nil {
			return err
		}
		return nil
	})

	if err != nil {
		log.Fatalf("Error clearing bucket %s: %v", bucketName, err)
	} else {
		mylog.Printf("%s清理成功.请手动运行-compaction", bucketName)
	}
}

func CleanBucket(bucketName string) {
	if db == nil {
		mylog.Printf("%s 不存在旧库，跳过旧 bucket 清理。", DBName)
		return
	}
	var deleteCount int

	err := db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(bucketName))
		if b == nil {
			return fmt.Errorf("bucket %s not found", bucketName)
		}

		// 使用游标遍历bucket 正向键 k:v 32位openid:大宽int64 64位msgid:大宽int6
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			// 检查键或值是否包含冒号
			if bytes.Contains(k, []byte(":")) || bytes.Contains(v, []byte(":")) || bytes.Contains(k, []byte("row-")) {
				continue // 忽略包含冒号的键值对
			}

			// 检查值id的长度 这里是正向键
			id := string(k)
			if !ididentity.IsOpenID(id) {
				if err := c.Delete(); err != nil {
					return err
				}
				deleteCount++
			}
		}

		// 再次遍历处理reverseKey的情况 反向键 row-整数:string 32位openid/64位msgid
		for k, v := c.First(); k != nil; k, v = c.Next() {
			if strings.HasPrefix(string(k), "row-") {
				if bytes.Contains(k, []byte(":")) || bytes.Contains(v, []byte(":")) {
					continue // 忽略包含冒号的键值对
				}
				// 这里检查反向键是否是32位
				id := string(v)
				if !ididentity.IsOpenID(id) {
					if err := b.Delete(k); err != nil {
						return err
					}
					deleteCount++
				}
			}
		}

		return nil
	})

	if err != nil {
		log.Fatalf("Failed to clean bucket %s: %v", bucketName, err)
	}

	log.Printf("Cleaned %d entries from bucket %s.", deleteCount, bucketName)
}

func CompactionIdmap() {
	err := Compaction(dblocation.Resolve(DBName), dblocation.Resolve("idmap_compacted.db"))
	if err != nil {
		log.Fatalf("Failed to compact database: %v", err)
	} else {
		log.Println("Database compaction successful.")
		log.Println("请手动备份原始idmap.db(可选)并将idmap_compacted.db改名为idmap.db")
	}
}

// Compaction 创建一个新的数据库文件并复制现有的数据到这个新文件中
func Compaction(sourceDBPath, targetDBPath string) error {
	if db == nil {
		return fmt.Errorf("旧数据库不存在: %s", DBName)
	}
	// 创建目标数据库文件
	targetDB, err := bbolt.Open(targetDBPath, 0600, &bbolt.Options{Timeout: 1 * time.Second})
	if err != nil {
		return err
	}
	defer targetDB.Close()

	// 从源数据库复制数据到目标数据库
	err = db.View(func(tx *bbolt.Tx) error {
		return tx.ForEach(func(name []byte, b *bbolt.Bucket) error {
			// 在目标数据库中创建相同的bucket
			return targetDB.Update(func(tx2 *bbolt.Tx) error {
				bucket, err := tx2.CreateBucketIfNotExists(name)
				if err != nil {
					return err
				}
				// 复制所有键值对
				return b.ForEach(func(k, v []byte) error {
					return bucket.Put(k, v)
				})
			})
		})
	})

	if err != nil {
		return err
	}

	// 确保所有操作都已完成
	if err := targetDB.Sync(); err != nil {
		return err
	}

	return nil
}

func CloseDB() {
	if db != nil {
		_ = db.Close()
	}
	closeNewDBs()
	// 允许下一次访问重新打开新库（测试隔离/显式关闭后复用）。
	newDBOnce = sync.Once{}
}

func GenerateRowID(id string, length int) (int64, error) {
	// 计算MD5哈希值
	hasher := md5.New()
	hasher.Write([]byte(id))
	hash := hex.EncodeToString(hasher.Sum(nil))

	// 只保留数字
	var digitsBuilder strings.Builder
	for _, r := range hash {
		if r >= '0' && r <= '9' {
			digitsBuilder.WriteRune(r)
		}
	}
	digits := digitsBuilder.String()

	// 取出需要长度的数字或补足0
	var rowIDStr string
	if len(digits) >= length {
		rowIDStr = digits[:length]
	} else {
		// 补足0到右侧
		rowIDStr = digits + strings.Repeat("0", length-len(digits))
	}

	// 将数字字符串转换为int64
	rowID, err := strconv.ParseInt(rowIDStr, 10, 64)
	if err != nil {
		return 0, err
	}

	return rowID, nil
}

// uinPrefix 返回 UIN 前缀，多 Bot 隔离时用
func uinPrefix() string {
	if config.GetIdmapIsolation() {
		uin := config.GetUinStr()
		if uin != "" {
			return uin + ":"
		}
	}
	return ""
}

// uinKey 给 OpenID 加上 UIN 前缀（隔离时），旧格式返回原样
func uinKey(raw string) string {
	prefix := uinPrefix()
	if prefix == "" {
		return raw
	}
	return prefix + raw
}

// uinRowKey 给反向 key 加上 UIN 前缀
func uinRowKey(rowID string) string {
	prefix := uinPrefix()
	if prefix == "" {
		return "row-" + rowID
	}
	return "row-" + prefix + rowID
}

// stripUinPrefix 去掉返回值中的 UIN 前缀
func stripUinPrefix(val string) string {
	prefix := uinPrefix()
	if prefix == "" || !strings.HasPrefix(val, prefix) {
		return val
	}
	return strings.TrimPrefix(val, prefix)
}

// 检查id和value是否是转换关系
func CheckValue(id string, value int64) bool {
	// 计算int64值的长度
	length := len(strconv.FormatInt(value, 10))

	// 使用generateRowID转换id
	generatedValue, err := GenerateRowID(id, length)
	if err != nil {
		fmt.Println("Error:", err)
		return false
	}

	// 比较生成的值与给定的值，如果相等返回false，不相等返回true
	return generatedValue != value
}

func CheckValuev2(value int64) bool {
	var isbinded bool
	if value < 100000 {
		isbinded = false
	} else {
		isbinded = true
	}
	return isbinded
}

// 根据a储存b
// 优先 idmap-identity.db（新库），迁移期间双写到旧 idmap.db
func StoreID(id string) (int64, error) {
	initNewDBs()

	// 迁移完成后直接走新库，不再写旧库
	if isMigrationComplete() {
		return storeIdentity(id)
	}

	// 先检查新库是否已有该映射
	existing, err := retrieveIdentity(id)
	if err == nil {
		vID, _ := strconv.ParseInt(existing, 10, 64)
		return vID, nil
	}

	// 迁移期间：走旧库逻辑 + 双写到新库
	var newRow int64
	key := uinKey(id)       // 隔离时加 UIN 前缀
	revKey := uinRowKey("") // "row-" 或 "row-{UIN}"

	if hasOldDB() {
		err = db.Update(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(BucketName))

			existingRowBytes := b.Get([]byte(key))
			if existingRowBytes != nil {
				newRow = int64(binary.BigEndian.Uint64(existingRowBytes))
				return nil
			}
			if !config.GetHashIDValue() {
				currentRowBytes := b.Get([]byte(CounterKey))
				if currentRowBytes == nil {
					newRow = 1
				} else {
					currentRow := binary.BigEndian.Uint64(currentRowBytes)
					newRow = int64(currentRow) + 1
				}
			} else {
				var err error
				maxDigits := 18
				for digits := 9; digits <= maxDigits; digits++ {
					newRow, err = GenerateRowID(id, digits)
					if err != nil {
						return err
					}
					rowKey := uinRowKey(strconv.FormatInt(newRow, 10))
					if b.Get([]byte(rowKey)) == nil {
						break
					}
					if digits == maxDigits {
						return fmt.Errorf("unable to find a unique row ID after %d attempts", maxDigits-8)
					}
				}
			}

			rowBytes := make([]byte, 8)
			binary.BigEndian.PutUint64(rowBytes, uint64(newRow))
			if !config.GetHashIDValue() {
				b.Put([]byte(CounterKey), rowBytes)
			}
			b.Put([]byte(key), rowBytes)
			b.Put([]byte(revKey+strconv.FormatInt(newRow, 10)), []byte(key))

			// 兼容模式：同时写旧格式
			if config.GetIdmapIsolation() && config.GetIdmapLegacyCompat() {
				b.Put([]byte(id), rowBytes) // 旧前向
			}
			return nil
		})
	} else {
		// 没有旧库，直接走新库
		return storeIdentity(id)
	}

	// 双写到新库
	if err == nil && ididentity.IsOpenID(id) {
		newDBStore(id, newRow)
	}

	return newRow, err
}

// 根据a储存b
func StoreCache(id string) (int64, error) {
	if db == nil {
		return 0, fmt.Errorf("旧数据库不存在: %s", DBName)
	}
	var newRow int64
	key := uinKey(id)
	revPrefix := uinRowKey("")

	err := db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(CacheBucketName))

		existingRowBytes := b.Get([]byte(key))
		if existingRowBytes != nil {
			newRow = int64(binary.BigEndian.Uint64(existingRowBytes))
			return nil
		}
		if !config.GetHashIDValue() {
			currentRowBytes := b.Get([]byte(CounterKey))
			if currentRowBytes == nil {
				newRow = 1
			} else {
				currentRow := binary.BigEndian.Uint64(currentRowBytes)
				newRow = int64(currentRow) + 1
			}
		} else {
			var err error
			maxDigits := 18
			for digits := 9; digits <= maxDigits; digits++ {
				newRow, err = GenerateRowID(id, digits)
				if err != nil {
					return err
				}
				rowKey := uinRowKey(strconv.FormatInt(newRow, 10))
				if b.Get([]byte(rowKey)) == nil {
					break
				}
				if digits == maxDigits {
					return fmt.Errorf("unable to find a unique row ID after %d attempts", maxDigits-8)
				}
			}
		}

		rowBytes := make([]byte, 8)
		binary.BigEndian.PutUint64(rowBytes, uint64(newRow))
		if !config.GetHashIDValue() {
			b.Put([]byte(CounterKey), rowBytes)
		}
		b.Put([]byte(key), rowBytes)
		b.Put([]byte(revPrefix+strconv.FormatInt(newRow, 10)), []byte(key))

		if config.GetIdmapIsolation() && config.GetIdmapLegacyCompat() {
			b.Put([]byte(id), rowBytes)
		}
		return nil
	})

	return newRow, err
}

func SimplifiedStoreID(id string) (int64, error) {
	return storeIdentity(id)
}

// SimplifiedStoreID 根据a储存b 储存一半
func SimplifiedStoreIDv2(id string) (int64, error) {
	//是否使用grpc
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.SimplifiedStoreIDRequest{IdOrRow: id}
		resp, err := GrpcClient.SimplifiedStoreIDV2(context.Background(), req)
		if err != nil {
			return 0, fmt.Errorf("gRPC call failed: %v", err)
		}
		return resp.Row, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=13&id=%s", protocol, serverDir, portValue, id)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return 0, fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return 0, fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return 0, fmt.Errorf("error response from server: %s", response["error"])
		}

		rowValue, ok := response["row"].(float64)
		if !ok {
			return 0, fmt.Errorf("invalid response format")
		}

		return int64(rowValue), nil
	}

	// 如果lotus为假,或不走idmaps是真,就保持原来的store的方法
	return SimplifiedStoreID(id)
}

// 群号 然后 用户号
func StoreIDPro(id string, subid string) (int64, int64, error) {
	if db == nil {
		return 0, 0, fmt.Errorf("旧数据库不存在: %s", DBName)
	}
	var newRowID, newSubRowID int64
	var err error

	// 构造带 UIN 前缀的 key
	keyID := uinKey(id)
	keySubID := uinKey(subid)
	forwardKey := fmt.Sprintf("%s:%s", keyID, keySubID)
	reverseValue := fmt.Sprintf("%s:%s", keyID, keySubID)

	err = db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(BucketName))

		existingForwardValue := b.Get([]byte(forwardKey))
		if existingForwardValue != nil {
			fmt.Sscanf(string(existingForwardValue), "%d:%d", &newRowID, &newSubRowID)
			return nil
		}

		newRowID, err = GenerateRowID(keyID, 9)
		if err != nil {
			return err
		}

		newSubRowID, err = GenerateRowID(keySubID, 9)
		if err != nil {
			return err
		}
		reverseKey := fmt.Sprintf("%s:%s", uinKey(strconv.FormatInt(newRowID, 10)), uinKey(strconv.FormatInt(newSubRowID, 10)))
		forwardValue := fmt.Sprintf("%d:%d", newRowID, newSubRowID)

		b.Put([]byte(forwardKey), []byte(forwardValue))
		b.Put([]byte(reverseKey), []byte(reverseValue))

		// 兼容模式：双写旧格式
		if config.GetIdmapIsolation() && config.GetIdmapLegacyCompat() {
			oldForwardKey := fmt.Sprintf("%s:%s", id, subid)
			oldReverseKey := fmt.Sprintf("%d:%d", newRowID, newSubRowID)
			if b.Get([]byte(oldForwardKey)) == nil {
				b.Put([]byte(oldForwardKey), []byte(forwardValue))
			}
			if b.Get([]byte(oldReverseKey)) == nil {
				b.Put([]byte(oldReverseKey), []byte(reverseValue))
			}
		}

		return nil
	})

	return newRowID, newSubRowID, err
}

// StoreIDv2 根据a储存b
func StoreIDv2(id string) (int64, error) {
	//是否使用grpc
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.StoreIDRequest{IdOrRow: id}
		resp, err := GrpcClient.StoreIDV2(context.Background(), req)
		if err != nil {
			return 0, fmt.Errorf("gRPC call failed: %v", err)
		}
		return resp.Row, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=1&id=%s", protocol, serverDir, portValue, id)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return 0, fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return 0, fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return 0, fmt.Errorf("error response from server: %s", response["error"])
		}

		rowValue, ok := response["row"].(float64)
		if !ok {
			return 0, fmt.Errorf("invalid response format")
		}

		return int64(rowValue), nil
	}

	return storeIdentity(id)
}

// StoreCachev2 根据a储存b
func StoreCachev2(id string) (int64, error) {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.StoreCacheRequest{IdOrRow: id}
		resp, err := GrpcClient.StoreCacheV2(context.Background(), req)
		if err != nil {
			return 0, fmt.Errorf("gRPC call failed: %v", err)
		}
		return resp.Row, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=16&id=%s", protocol, serverDir, portValue, id)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return 0, fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return 0, fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return 0, fmt.Errorf("error response from server: %s", response["error"])
		}

		rowValue, ok := response["row"].(float64)
		if !ok {
			return 0, fmt.Errorf("invalid response format")
		}

		return int64(rowValue), nil
	}

	return StoreMsgID(id)
}

// 群号 然后 用户号
func StoreIDv2Pro(id string, subid string) (int64, int64, error) {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.StoreIDProRequest{IdOrRow: id, Subid: subid}
		resp, err := GrpcClient.StoreIDV2Pro(context.Background(), req)
		if err != nil {
			return 0, 0, fmt.Errorf("gRPC call failed: %v", err)
		}
		return resp.Row, resp.SubRow, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=8&id=%s&subid=%s", protocol, serverDir, portValue, id, subid)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return 0, 0, fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return 0, 0, fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return 0, 0, fmt.Errorf("error response from server: %s", response["error"])
		}

		newRowValue, ok := response["row"].(float64)
		if !ok {
			return 0, 0, fmt.Errorf("invalid response format for row")
		}

		newSubRowValue, ok := response["subRow"].(float64)
		if !ok {
			return 0, 0, fmt.Errorf("invalid response format for subRow")
		}

		return int64(newRowValue), int64(newSubRowValue), nil
	}

	row, err := StoreIDv2(id)
	if err != nil {
		return 0, 0, err
	}
	subRow, err := StoreIDv2(subid)
	if err != nil {
		return 0, 0, err
	}
	return row, subRow, nil
}

// 根据b得到a
func RetrieveRowByID(rowid string) (string, error) {
	initNewDBs()

	// 热路径：新库优先，查不到回退旧库
	if id, ok := newDBLookup(rowid); ok {
		return id, nil
	}

	// 旧库兜底
	var id string
	if hasOldDB() {
		err := db.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(BucketName))

			newKey := uinRowKey(rowid)
			idBytes := b.Get([]byte(newKey))
			if idBytes != nil {
				id = stripUinPrefix(string(idBytes))
				return nil
			}
			idBytes = b.Get([]byte("row-" + rowid))
			if idBytes == nil {
				return ErrKeyNotFound
			}
			id = string(idBytes)
			return nil
		})
		if err == nil {
			return id, nil
		}
	}

	// 逆向映射找不到，通过正向条目兜底扫描
	virtualID, parseErr := strconv.ParseInt(rowid, 10, 64)
	if parseErr == nil {
		_ = identityDB.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(IdentityBucketName))
			c := b.Cursor()
			for k, v := c.First(); k != nil; k, v = c.Next() {
				if len(v) == 8 && binary.BigEndian.Uint64(v) == uint64(virtualID) {
					id = stripUinPrefix(string(k))
					break
				}
			}
			return nil
		})
		if id != "" {
			return id, nil
		}
	}

	return "", ErrKeyNotFound
}

// 根据b得到a
func RetrieveRowByCache(rowid string) (string, error) {
	if db == nil {
		return "", fmt.Errorf("旧数据库不存在: %s", DBName)
	}
	var id string
	err := db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(CacheBucketName))

		newKey := uinRowKey(rowid)
		idBytes := b.Get([]byte(newKey))
		if idBytes != nil {
			id = stripUinPrefix(string(idBytes))
			return nil
		}
		idBytes = b.Get([]byte("row-" + rowid))
		if idBytes == nil {
			return ErrKeyNotFound
		}
		id = string(idBytes)
		return nil
	})

	return id, err
}

// 群号 然后 用户号
func RetrieveRowByIDv2Pro(newRowID string, newSubRowID string) (string, string, error) {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.RetrieveRowByIDProRequest{IdOrRow: newRowID, Subid: newSubRowID}
		resp, err := GrpcClient.RetrieveRowByIDV2Pro(context.Background(), req)
		if err != nil {
			return "", "", fmt.Errorf("gRPC call failed: %v", err)
		}
		return resp.Id, resp.Subid, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=9&id=%s&subid=%s", protocol, serverDir, portValue, newRowID, newSubRowID)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return "", "", fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return "", "", fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", "", fmt.Errorf("error response from server: %s", response["error"])
		}

		id, ok := response["id"].(string)
		if !ok {
			return "", "", fmt.Errorf("invalid response format for id")
		}

		subid, ok := response["subid"].(string)
		if !ok {
			return "", "", fmt.Errorf("invalid response format for subid")
		}

		return id, subid, nil
	}

	id, err := RetrieveRowByIDv2(newRowID)
	if err != nil {
		return "", "", err
	}
	subid, err := RetrieveRowByIDv2(newSubRowID)
	if err != nil {
		return "", "", err
	}
	return id, subid, nil
}

// 群号 还有用户号
func RetrieveRowByIDPro(newRowID, newSubRowID string) (string, string, error) {
	if db == nil {
		return "", "", fmt.Errorf("旧数据库不存在: %s", DBName)
	}
	var id, subid string

	err := db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(BucketName))

		// 先查新格式反向 key（带 UIN 前缀）
		newReverseKey := fmt.Sprintf("%s:%s", uinKey(newRowID), uinKey(newSubRowID))
		reverseValueBytes := b.Get([]byte(newReverseKey))
		if reverseValueBytes == nil {
			// 再查旧格式（兼容）
			oldReverseKey := fmt.Sprintf("%s:%s", newRowID, newSubRowID)
			reverseValueBytes = b.Get([]byte(oldReverseKey))
		}
		if reverseValueBytes == nil {
			return ErrKeyNotFound
		}

		reverseValue := string(reverseValueBytes)
		parts := strings.Split(reverseValue, ":")
		if len(parts) != 2 {
			return fmt.Errorf("invalid format for reverse key value")
		}

		id = stripUinPrefix(parts[0])
		subid = stripUinPrefix(parts[1])

		return nil
	})

	return id, subid, err
}

// RetrieveRowByIDv2 根据b得到a
func RetrieveRowByIDv2(rowid string) (string, error) {
	// 根据portValue确定协议
	protocol := "http"
	portValue := config.GetPortValue()
	if portValue == "443" || config.GetForceSsl() {
		protocol = "https"
	}
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.RetrieveRowByIDRequest{IdOrRow: rowid}
		resp, err := GrpcClient.RetrieveRowByIDV2(context.Background(), req)
		if err != nil {
			return "", fmt.Errorf("gRPC call failed: %v", err)
		}
		return resp.Id, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=2&id=%s", protocol, serverDir, portValue, rowid)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return "", fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return "", fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("error response from server: %s", response["error"])
		}

		idValue, ok := response["id"].(string)
		if !ok {
			return "", fmt.Errorf("invalid response format")
		}

		return idValue, nil
	}

	// 热路径：新库优先，查不到回退旧库（不写回，由后台迁移协程负责）
	if id, ok := newDBLookup(rowid); ok {
		return id, nil
	}

	// 逆向映射查不到时，通过正向条目兜底：查找值等于 rowid 的键
	virtualID, err := strconv.ParseInt(rowid, 10, 64)
	if err == nil {
		initNewDBs()
		var id string
		_ = identityDB.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(IdentityBucketName))
			c := b.Cursor()
			for k, v := c.First(); k != nil; k, v = c.Next() {
				if len(v) == 8 && binary.BigEndian.Uint64(v) == uint64(virtualID) {
					id = stripUinPrefix(string(k))
					break
				}
			}
			return nil
		})
		if id != "" {
			return id, nil
		}
	}

	return "", ErrKeyNotFound
}

// RetrieveRowByCachev2 根据b得到a
func RetrieveRowByCachev2(rowid string) (string, error) {
	// 根据portValue确定协议
	protocol := "http"
	portValue := config.GetPortValue()
	if portValue == "443" || config.GetForceSsl() {
		protocol = "https"
	}
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.RetrieveRowByCacheRequest{IdOrRow: rowid}
		resp, err := GrpcClient.RetrieveRowByCacheV2(context.Background(), req)
		if err != nil {
			return "", fmt.Errorf("gRPC call failed: %v", err)
		}
		return resp.Id, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=17&id=%s", protocol, serverDir, portValue, rowid)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return "", fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return "", fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("error response from server: %s", response["error"])
		}

		idValue, ok := response["id"].(string)
		if !ok {
			return "", fmt.Errorf("invalid response format")
		}

		return idValue, nil
	}

	// 热路径：新库优先，查不到回退旧库（不写回，由后台迁移协程负责）
	if id, ok := newDBMsgLookup(rowid); ok {
		return id, nil
	}
	return "", ErrKeyNotFound
}

// 根据a 以b为类别 储存c
func WriteConfig(sectionName, keyName, value string) error {
	initNewDBs()
	key := joinSectionAndKey(sectionName, keyName)

	// 写新库（主库）
	err := identityDB.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(ConfigBucket))
		if b == nil {
			mylog.Printf("Bucket %s not found in identityDB", ConfigBucket)
			return fmt.Errorf("bucket %s not found in identityDB", ConfigBucket)
		}
		err := b.Put(key, []byte(value))
		if err != nil {
			mylog.Printf("Error putting data into identityDB with key %s: %v", key, err)
			return fmt.Errorf("failed to put data into identityDB with key %s: %w", key, err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	// 迁移期间写旧库
	if hasOldDB() && !isMigrationComplete() {
		_ = configAndUserInfoDB().Update(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(ConfigBucket))
			if b == nil {
				return nil
			}
			return b.Put(key, []byte(value))
		})
	}

	return nil
}

// WriteConfigv2 根据a以b为类别储存c
func WriteConfigv2(sectionName, keyName, value string) error {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.WriteConfigRequest{Section: sectionName, Subtype: keyName, Value: value}
		_, err := GrpcClient.WriteConfigV2(context.Background(), req)
		if err != nil {
			return err
		}
		return nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL和参数
		baseURL := fmt.Sprintf("%s://%s:%s/getid", protocol, serverDir, portValue)

		params := url.Values{}
		params.Add("type", "3")
		params.Add("id", sectionName)
		params.Add("subtype", keyName)
		params.Add("value", value)
		url := baseURL + "?" + params.Encode()

		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("error response from server: %s", resp.Status)
		}

		return nil
	}

	// 如果lotus为假,则使用原始方法在本地写入配置
	return WriteConfig(sectionName, keyName, value)
}

// 根据a和b取出c
func ReadConfig(sectionName, keyName string) (string, error) {
	initNewDBs()
	key := joinSectionAndKey(sectionName, keyName)

	// 新库优先
	var result string
	err := identityDB.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(ConfigBucket))
		if b == nil {
			return fmt.Errorf("bucket not found in identityDB")
		}
		v := b.Get(key)
		if v == nil {
			return fmt.Errorf("key '%s' in section '%s' does not exist", keyName, sectionName)
		}
		result = string(v)
		return nil
	})
	if err == nil {
		return result, nil
	}

	// 迁移期间回退旧库
	if hasOldDB() && !isMigrationComplete() {
		err = configAndUserInfoDB().View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(ConfigBucket))
			if b == nil {
				return fmt.Errorf("bucket not found")
			}
			v := b.Get(key)
			if v == nil {
				return fmt.Errorf("key '%s' in section '%s' does not exist", keyName, sectionName)
			}
			result = string(v)
			return nil
		})
		return result, err
	}

	return "", err
}

// DeleteConfig根据sectionName和keyName删除指定的键值对
func DeleteConfig(sectionName, keyName string) error {
	return configAndUserInfoDB().Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(ConfigBucket))
		if b == nil {
			return fmt.Errorf("bucket %s does not exist", ConfigBucket)
		}

		key := joinSectionAndKey(sectionName, keyName)
		err := b.Delete(key)
		if err != nil {
			return fmt.Errorf("failed to delete data with key %s: %w", key, err)
		}

		return nil
	})
}

// DeleteConfigv2 根据sectionName和keyName远程删除配置
func DeleteConfigv2(sectionName, keyName string) error {
	// 根据portValue确定协议
	protocol := "http"
	portValue := config.GetPortValue()
	if portValue == "443" || config.GetForceSsl() {
		protocol = "https"
	}

	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.DeleteConfigRequest{Section: sectionName, Subtype: keyName}
		_, err := GrpcClient.DeleteConfigV2(context.Background(), req)
		if err != nil {
			return fmt.Errorf("gRPC call failed: %v", err)
		}
		return nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()

		// 构建请求URL和参数
		baseURL := fmt.Sprintf("%s://%s:%s/getid", protocol, serverDir, portValue)
		params := url.Values{}
		params.Add("type", "15") // type 15是用于删除操作的
		params.Add("id", sectionName)
		params.Add("subtype", keyName)
		url := baseURL + "?" + params.Encode()

		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 如果HTTP状态码是200 OK，表示操作成功完成
		if resp.StatusCode == http.StatusOK {
			// 成功，可以返回nil或者根据需要返回具体的成功消息
			return nil
		} else {
			// 如果状态码不是200 OK，返回错误信息
			return fmt.Errorf("error response from server: %s", resp.Status)
		}
	}

	// 如果lotus为假,则使用原始方法在本地删除配置
	return DeleteConfig(sectionName, keyName) // 假设你已经有了一个本地删除的方法
}

// ReadConfigv2 根据a和b取出c
func ReadConfigv2(sectionName, keyName string) (string, error) {
	// 根据portValue确定协议
	protocol := "http"
	portValue := config.GetPortValue()
	if portValue == "443" || config.GetForceSsl() {
		protocol = "https"
	}
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.ReadConfigRequest{Section: sectionName, Subtype: keyName}
		resp, err := GrpcClient.ReadConfigV2(context.Background(), req)
		if err != nil {
			return "", fmt.Errorf("gRPC call failed: %v", err)
		}
		return resp.Value, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()

		// 构建请求URL和参数
		baseURL := fmt.Sprintf("%s://%s:%s/getid", protocol, serverDir, portValue)
		params := url.Values{}
		params.Add("type", "4")
		params.Add("id", sectionName)
		params.Add("subtype", keyName)
		url := baseURL + "?" + params.Encode()

		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return "", fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("error response from server: %s", resp.Status)
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, maxIDMapResponseBytes+1))
		if err != nil {
			return "", fmt.Errorf("failed to read response body: %v", err)
		}
		if int64(len(body)) > maxIDMapResponseBytes {
			return "", fmt.Errorf("response body exceeds %d bytes", maxIDMapResponseBytes)
		}

		var responseMap map[string]interface{}
		if err := json.Unmarshal(body, &responseMap); err != nil {
			return "", fmt.Errorf("failed to unmarshal response: %v", err)
		}

		if value, ok := responseMap["value"]; ok {
			return fmt.Sprintf("%v", value), nil
		}

		return "", fmt.Errorf("value not found in response")
	}

	// 如果lotus为假,则使用原始方法在本地读取配置
	return ReadConfig(sectionName, keyName)
}

// 灵感,ini配置文件
func joinSectionAndKey(sectionName, keyName string) []byte {
	return []byte(sectionName + ":" + keyName)
}

// UpdateVirtualValue 更新旧的虚拟值到新的虚拟值的映射
// 优先 idmap-identity.db（新库），迁移期间同时写旧库 idmap.db
// 隔离模式下：不迁移，在新旧库各新增一条 alias 映射
func UpdateVirtualValue(oldRowValue, newRowValue int64) error {
	initNewDBs()

	// 从旧库查 OpenID（新旧库一致，旧库确保能找到第一次映射）
	var id string
	if hasOldDB() {
		_ = db.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(BucketName))
			oldRowKey := uinRowKey(strconv.FormatInt(oldRowValue, 10))
			idBytes := b.Get([]byte(oldRowKey))
			if idBytes == nil {
				idBytes = b.Get([]byte(fmt.Sprintf("row-%d", oldRowValue)))
			}
			if idBytes != nil {
				id = stripUinPrefix(string(idBytes))
			}
			return nil
		})
	}
	// 旧库查不到则查新库
	if id == "" {
		revKey := uinRowKey(strconv.FormatInt(oldRowValue, 10))
		_ = identityDB.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(IdentityBucketName))
			idBytes := b.Get([]byte(revKey))
			if idBytes != nil {
				id = stripUinPrefix(string(idBytes))
			}
			return nil
		})
	}
	// 逆向映射查不到时，通过正向条目兜底：查找值等于 oldRowValue 的键
	if id == "" {
		oldRowBytes := make([]byte, 8)
		binary.BigEndian.PutUint64(oldRowBytes, uint64(oldRowValue))
		_ = identityDB.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(IdentityBucketName))
			c := b.Cursor()
			for k, v := c.First(); k != nil; k, v = c.Next() {
				if len(v) == 8 && binary.BigEndian.Uint64(v) == uint64(oldRowValue) {
					id = stripUinPrefix(string(k))
					break
				}
			}
			return nil
		})
	}
	if id == "" {
		return fmt.Errorf("不存在:%v", oldRowValue)
	}

	if config.GetIdmapIsolation() {
		// === 隔离模式：新增 alias ===
		aliasKey := uinKey(strconv.FormatInt(newRowValue, 10))
		oldRowBytes := make([]byte, 8)
		binary.BigEndian.PutUint64(oldRowBytes, uint64(oldRowValue))

		// 写新库
		_ = identityDB.Update(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(IdentityBucketName))
			b.Put([]byte(aliasKey), oldRowBytes)
			return nil
		})
		// 迁移期间写旧库
		if hasOldDB() && !isMigrationComplete() {
			_ = db.Update(func(tx *bbolt.Tx) error {
				b := tx.Bucket([]byte(BucketName))
				b.Put([]byte(aliasKey), oldRowBytes)
				if config.GetIdmapLegacyCompat() {
					b.Put([]byte(strconv.FormatInt(newRowValue, 10)), oldRowBytes)
				}
				return nil
			})
		}
		return nil
	}

	// === 非隔离模式 ===
	// 检查新虚拟值是否已存在（查新库）
	// 注意：newRowValue=0 表示解绑操作，uin:row-0 几乎一定存在（其他被解绑用户也有它）
	// 此时跳过检查，否则解绑 API 永远返回 "已存在"
	if newRowValue != 0 {
		newRevKey := uinRowKey(strconv.FormatInt(newRowValue, 10))
		_ = identityDB.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(IdentityBucketName))
			if b.Get([]byte(newRevKey)) != nil {
				id = "__EXISTS__"
			}
			return nil
		})
		if id == "__EXISTS__" {
			return fmt.Errorf("%v :已存在", newRowValue)
		}
	}

	newRowBytes := make([]byte, 8)
	binary.BigEndian.PutUint64(newRowBytes, uint64(newRowValue))
	key := uinKey(id)
	revPrefix := uinRowKey("")

	// 写新库（主库）
	_ = identityDB.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(IdentityBucketName))
		oldRevKey := revPrefix + strconv.FormatInt(oldRowValue, 10)
		b.Delete([]byte(oldRevKey))
		if newRowValue != 0 {
			b.Put([]byte(key), newRowBytes)
			b.Put([]byte(revPrefix+strconv.FormatInt(newRowValue, 10)), []byte(key))
		} else {
			// newRowValue == 0：彻底解绑
			// 1. 删除正向映射 uin:<OpenID>，否则下次查 row 仍能反查到 OpenID，等于没解绑
			b.Delete([]byte(key))
			// 2. 扫删所有指向同一 OpenID 的重复逆向条目 uin:row-*（迁移期间双写可能产生 2 row → 1 OpenID）
			c := b.Cursor()
			for k, v := c.Seek([]byte(revPrefix)); k != nil && strings.HasPrefix(string(k), revPrefix); k, v = c.Next() {
				if string(v) == string([]byte(key)) {
					b.Delete(k)
				}
			}
		}
		return nil
	})

	// 迁移期间写旧库
	if hasOldDB() && !isMigrationComplete() {
		_ = db.Update(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(BucketName))
			oldRowKey := fmt.Sprintf("row-%d", oldRowValue)
			b.Delete([]byte(oldRowKey))
			if newRowValue != 0 {
				b.Put([]byte(id), newRowBytes)
				b.Put([]byte(fmt.Sprintf("row-%d", newRowValue)), []byte(id))
			} else {
				// newRowValue == 0：旧库同步彻底解绑
				// 1. 删正向映射 <OpenID>
				b.Delete([]byte(id))
				// 2. 扫删所有指向同一 OpenID 的重复逆向条目 row-*（旧库格式 row-<N>）
				c := b.Cursor()
				for k, v := c.Seek([]byte("row-")); k != nil && strings.HasPrefix(string(k), "row-"); k, v = c.Next() {
					if string(v) == string([]byte(id)) {
						b.Delete(k)
					}
				}
			}
			return nil
		})
	}

	return nil
}

// RetrieveRealValue 根据虚拟值获取真实值，并返回虚拟值及其对应的真实值
func RetrieveRealValue(virtualValue int64) (string, string, error) {
	initNewDBs()
	virtualIDStr := strconv.FormatInt(virtualValue, 10)

	// 新库优先
	if id, ok := newDBLookup(virtualIDStr); ok {
		return virtualIDStr, id, nil
	}

	var realValue string

	// 迁移期间回退旧库
	if hasOldDB() && !isMigrationComplete() {
		err := db.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(BucketName))

			virtualKey := uinRowKey(virtualIDStr)
			realValueBytes := b.Get([]byte(virtualKey))
			if realValueBytes == nil {
				virtualKey = fmt.Sprintf("row-%d", virtualValue)
				realValueBytes = b.Get([]byte(virtualKey))
			}
			if realValueBytes == nil {
				return fmt.Errorf("no real value found for virtual value: %d", virtualValue)
			}
			realValue = stripUinPrefix(string(realValueBytes))
			return nil
		})
		if err == nil {
			return virtualIDStr, realValue, nil
		}
	}

	// 逆向映射找不到，通过正向条目兜底扫描
	_ = identityDB.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(IdentityBucketName))
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			if len(v) == 8 && binary.BigEndian.Uint64(v) == uint64(virtualValue) {
				realValue = stripUinPrefix(string(k))
				break
			}
		}
		return nil
	})
	if realValue != "" {
		return virtualIDStr, realValue, nil
	}

	return "", "", fmt.Errorf("no real value found for virtual value: %d", virtualValue)
}

// RetrieveVirtualValue 根据真实值获取虚拟值，并返回真实值及其对应的虚拟值
func RetrieveVirtualValue(realValue string) (string, string, error) {
	initNewDBs()
	key := uinKey(realValue)

	// 新库优先
	var virtualValue int64
	err := identityDB.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(IdentityBucketName))
		v := b.Get([]byte(key))
		if v == nil {
			return fmt.Errorf("no virtual value found for real value: %s", realValue)
		}
		virtualValue = int64(binary.BigEndian.Uint64(v))
		return nil
	})
	if err == nil {
		return realValue, fmt.Sprintf("%d", virtualValue), nil
	}

	// 迁移期间回退旧库
	if hasOldDB() && !isMigrationComplete() {
		err = db.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(BucketName))

			virtualValueBytes := b.Get([]byte(key))
			if virtualValueBytes == nil {
				virtualValueBytes = b.Get([]byte(realValue))
			}
			if virtualValueBytes == nil {
				return fmt.Errorf("no virtual value found for real value: %s", realValue)
			}
			virtualValue = int64(binary.BigEndian.Uint64(virtualValueBytes))
			return nil
		})
		if err != nil {
			return "", "", err
		}
		return realValue, fmt.Sprintf("%d", virtualValue), nil
	}

	return "", "", fmt.Errorf("no virtual value found for real value: %s", realValue)
}

// 更新真实值对应的虚拟值
func UpdateVirtualValuev2(oldRowValue, newRowValue int64) error {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.UpdateVirtualValueRequest{
			OldVirtualValue: oldRowValue,
			NewVirtualValue: newRowValue,
		}
		_, err := GrpcClient.UpdateVirtualValueV2(context.Background(), req)
		if err != nil {
			return fmt.Errorf("gRPC call failed: %v", err)
		}
		return nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 构建请求URL
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}
		url := fmt.Sprintf("%s://%s:%s/getid?type=5&oldRowValue=%d&newRowValue=%d", protocol, serverDir, portValue, oldRowValue, newRowValue)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("error response from server")
		}
		return nil
	}

	return UpdateVirtualValue(oldRowValue, newRowValue)
}

// RetrieveRealValuev2 根据虚拟值获取真实值
func RetrieveRealValuev2(virtualValue int64) (string, string, error) {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.RetrieveRealValueRequest{
			VirtualValue: virtualValue,
		}
		resp, err := GrpcClient.RetrieveRealValueV2(context.Background(), req)
		if err != nil {
			return "", "", err
		}
		return resp.Virtual, resp.Real, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}
		url := fmt.Sprintf("%s://%s:%s/getid?type=6&virtualValue=%d", protocol, serverDir, portValue, virtualValue)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return "", "", fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return "", "", fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", "", fmt.Errorf("error response from server")
		}

		realValue, ok := response["real"].(string)
		if !ok {
			return "", "", fmt.Errorf("invalid response format")
		}
		return fmt.Sprintf("%d", virtualValue), realValue, nil
	}

	real, err := retrieveIdentity(strconv.FormatInt(virtualValue, 10))
	if err != nil {
		return "", "", err
	}
	return fmt.Sprintf("%d", virtualValue), real, nil
}

// RetrieveVirtualValuev2 根据真实值获取虚拟值
func RetrieveVirtualValuev2(realValue string) (string, string, error) {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.RetrieveVirtualValueRequest{
			RealValue: realValue,
		}
		resp, err := GrpcClient.RetrieveVirtualValueV2(context.Background(), req)
		if err != nil {
			return "", "", err
		}
		return resp.Real, resp.Virtual, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=7&id=%s", protocol, serverDir, portValue, realValue)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return "", "", fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return "", "", fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", "", fmt.Errorf("error response from server: %s", response["error"])
		}

		virtualValue, ok := response["virtual"].(string)
		if !ok {
			return "", "", fmt.Errorf("invalid response format")
		}

		return realValue, virtualValue, nil
	}

	// 查旧库
	return RetrieveVirtualValue(realValue)
}

// 根据2个真实值 获取2个虚拟值 群号 然后 用户号
func RetrieveVirtualValuev2Pro(realValue string, realValueSub string) (string, string, error) {
	//是否使用grpc
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.RetrieveVirtualValueProRequest{
			IdOrRow: realValue,
			Subid:   realValueSub,
		}
		resp, err := GrpcClient.RetrieveVirtualValueV2Pro(context.Background(), req)
		if err != nil {
			return "", "", err
		}
		return resp.FirstValue, resp.SecondValue, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=9&id=%s&subid=%s", protocol, serverDir, portValue, realValue, realValueSub)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return "", "", fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return "", "", fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", "", fmt.Errorf("error response from server: %s", response["error"])
		}

		firstValue, ok := response["id"].(string)
		if !ok {
			return "", "", fmt.Errorf("invalid response format for first value")
		}

		secondValue, ok := response["subid"].(string)
		if !ok {
			return "", "", fmt.Errorf("invalid response format for second value")
		}

		return firstValue, secondValue, nil
	}

	_, firstValue, err := RetrieveVirtualValuev2(realValue)
	if err != nil {
		return "", "", err
	}
	_, secondValue, err := RetrieveVirtualValuev2(realValueSub)
	if err != nil {
		return "", "", err
	}
	return firstValue, secondValue, nil
}

// 根据2个真实值 获取2个虚拟值 群号 然后 用户号
func RetrieveVirtualValuePro(realValue string, realValueSub string) (string, string, error) {
	if db == nil {
		return "", "", fmt.Errorf("旧数据库不存在: %s", DBName)
	}
	var newRowID, newSubRowID string

	err := db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(BucketName))

		// 先查新格式（带 UIN 前缀）
		forwardKey := fmt.Sprintf("%s:%s", uinKey(realValue), uinKey(realValueSub))
		forwardValueBytes := b.Get([]byte(forwardKey))
		if forwardValueBytes == nil {
			// 再查旧格式
			forwardKey = fmt.Sprintf("%s:%s", realValue, realValueSub)
			forwardValueBytes = b.Get([]byte(forwardKey))
		}
		if forwardValueBytes == nil {
			return ErrKeyNotFound
		}

		forwardValue := string(forwardValueBytes)
		parts := strings.Split(forwardValue, ":")
		if len(parts) != 2 {
			return fmt.Errorf("invalid format for forward key value")
		}

		newRowID, newSubRowID = parts[0], parts[1]

		return nil
	})

	if err != nil {
		return "", "", err
	}

	return newRowID, newSubRowID, nil
}

// RetrieveRealValuePro 根据两个虚拟值获取相应的两个真实值 群号 然后 用户号
func RetrieveRealValuePro(virtualValue1, virtualValue2 int64) (string, string, error) {
	var realValue1, realValue2 string

	err := db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(BucketName))

		// 根据两个虚拟值构造键
		compositeKey := fmt.Sprintf("%d:%d", virtualValue1, virtualValue2)
		compositeValueBytes := b.Get([]byte(compositeKey))
		if compositeValueBytes == nil {
			return fmt.Errorf("no real values found for virtual values: %d, %d", virtualValue1, virtualValue2)
		}

		// 解析获取到的真实值
		compositeValue := string(compositeValueBytes)
		parts := strings.Split(compositeValue, ":")
		if len(parts) != 2 {
			return fmt.Errorf("invalid format for composite key value: %s", compositeValue)
		}

		realValue1, realValue2 = parts[0], parts[1]

		return nil
	})

	if err != nil {
		return "", "", err
	}

	return realValue1, realValue2, nil
}

// RetrieveRealValuesv2Pro 根据两个虚拟值获取两个真实值 群号 然后 用户号
func RetrieveRealValuesv2Pro(virtualValue int64, virtualValueSub int64) (string, string, error) {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.RetrieveRealValueRequestPro{
			VirtualValue:    virtualValue,
			VirtualValueSub: virtualValueSub,
		}
		resp, err := GrpcClient.RetrieveRealValueV2Pro(context.Background(), req)
		if err != nil {
			return "", "", err
		}
		return resp.Virtual, resp.Real, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getrealvalues?type=11&id=%d&subid=%d", protocol, serverDir, portValue, virtualValue, virtualValueSub)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return "", "", fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return "", "", fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", "", fmt.Errorf("error response from server: %s", response["error"])
		}

		firstRealValue, ok := response["firstRealValue"].(string)
		if !ok {
			return "", "", fmt.Errorf("invalid response format for first real value")
		}

		secondRealValue, ok := response["secondRealValue"].(string)
		if !ok {
			return "", "", fmt.Errorf("invalid response format for second real value")
		}

		return firstRealValue, secondRealValue, nil
	}

	firstRealValue, err := retrieveIdentity(strconv.FormatInt(virtualValue, 10))
	if err != nil {
		return "", "", err
	}
	secondRealValue, err := retrieveIdentity(strconv.FormatInt(virtualValueSub, 10))
	if err != nil {
		return "", "", err
	}
	return firstRealValue, secondRealValue, nil
}

// UpdateVirtualValuePro 更新一对旧虚拟值到新虚拟值的映射 旧群号 新群号 旧用户 新用户
func UpdateVirtualValuePro(oldVirtualValue1, newVirtualValue1, oldVirtualValue2, newVirtualValue2 int64) error {
	if db == nil {
		return fmt.Errorf("旧数据库不存在: %s", DBName)
	}
	return db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(BucketName))
		// 构造旧和新的复合键
		oldCompositeKey := fmt.Sprintf("%d:%d", oldVirtualValue1, oldVirtualValue2)
		newCompositeKey := fmt.Sprintf("%d:%d", newVirtualValue1, newVirtualValue2)
		// 检查旧复合键是否存在
		compositeValueBytes := b.Get([]byte(oldCompositeKey))
		if compositeValueBytes == nil {
			return fmt.Errorf("不存在的复合虚拟值：%d-%d", oldVirtualValue1, oldVirtualValue2)
		}
		// 检查新复合键是否已经存在
		if b.Get([]byte(newCompositeKey)) != nil {
			return fmt.Errorf("该复合虚拟值已存在：%d-%d", newVirtualValue1, newVirtualValue2)
		}
		// 删除旧的复合键和正向键
		if err := b.Delete([]byte(oldCompositeKey)); err != nil {
			return err
		}
		if err := b.Delete(compositeValueBytes); err != nil {
			return err
		}
		// 反向键
		if err := b.Put([]byte(newCompositeKey), []byte(compositeValueBytes)); err != nil {
			return err
		}
		// 正向键
		if err := b.Put(compositeValueBytes, []byte(newCompositeKey)); err != nil {
			return err
		}

		return nil
	})
}

// UpdateVirtualValuev2Pro 根据配置更新两对虚拟值 旧群 新群 旧用户 新用户
func UpdateVirtualValuev2Pro(oldVirtualValue1, newVirtualValue1, oldVirtualValue2, newVirtualValue2 int64) error {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.UpdateVirtualValueProRequest{
			OldVirtualValue_1: oldVirtualValue1,
			NewVirtualValue_1: newVirtualValue1,
			OldVirtualValue_2: oldVirtualValue2,
			NewVirtualValue_2: newVirtualValue2,
		}
		_, err := GrpcClient.UpdateVirtualValueV2Pro(context.Background(), req)
		if err != nil {
			return err
		}
		return nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 构建请求URL
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		url := fmt.Sprintf("%s://%s:%s/getid?type=12&oldVirtualValue1=%d&newVirtualValue1=%d&oldVirtualValue2=%d&newVirtualValue2=%d",
			protocol, serverDir, portValue, oldVirtualValue1, newVirtualValue1, oldVirtualValue2, newVirtualValue2)

		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("error response from server")
		}
		return nil
	}

	if err := UpdateVirtualValue(oldVirtualValue1, newVirtualValue1); err != nil {
		return err
	}
	return UpdateVirtualValue(oldVirtualValue2, newVirtualValue2)
}

// sub 要匹配的类型 typesuffix 相当于:type 的type
func FindKeysBySubAndType(sub string, typeSuffix string) ([]string, error) {
	var ids []string

	err := configAndUserInfoDB().View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(ConfigBucket))
		if b == nil {
			return fmt.Errorf("bucket %s not found", ConfigBucket)
		}

		return b.ForEach(func(k, v []byte) error {
			key := string(k)
			value := string(v)

			// 检查键是否以:type结尾，并且值是否匹配sub
			if strings.HasSuffix(key, typeSuffix) && value == sub {
				// 提取id部分
				id := strings.Split(key, ":")[0]
				ids = append(ids, id)
			}
			return nil
		})
	})

	if err != nil {
		return nil, err
	}

	return ids, nil
}

// 取相同前缀下的所有key的:后边 比如取群成员列表
func FindSubKeysById(id string) ([]string, error) {
	if db == nil {
		return nil, fmt.Errorf("旧数据库不存在: %s", DBName)
	}
	var subKeys []string

	err := db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte("ids"))
		if b == nil {
			return fmt.Errorf("bucket %s not found", "ids")
		}

		c := b.Cursor()
		prefix := []byte(id + ":")
		for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Next() {
			keyParts := bytes.Split(k, []byte(":"))
			if len(keyParts) == 2 {
				subKeys = append(subKeys, string(keyParts[1]))
			}
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	return subKeys, nil
}

// FindSubKeysByIdPro 根据1个值获取key中的k:v给出k获取所有v，通过网络调用
func FindSubKeysByIdPro(id string) ([]string, error) {
	if GrpcClient != nil && config.GetLotusGrpc() && config.GetLotusValue() {
		// 使用 gRPC 调用
		req := &proto.FindSubKeysRequest{
			Id: id,
		}
		resp, err := GrpcClient.FindSubKeysByIdPro(context.Background(), req)
		if err != nil {
			return nil, err
		}
		return resp.Keys, nil
	} else if config.GetLotusValue() && !config.GetLotusWithoutIdmaps() {
		// 使用网络请求方式
		serverDir := config.GetServer_dir()
		portValue := config.GetPortValue()

		// 根据portValue确定协议
		protocol := "http"
		if portValue == "443" || config.GetForceSsl() {
			protocol = "https"
		}

		// 构建请求URL
		url := fmt.Sprintf("%s://%s:%s/getid?type=14&id=%s", protocol, serverDir, portValue, id)
		resp, err := idmapHTTPClient.Get(url)
		if err != nil {
			return nil, fmt.Errorf("failed to send request: %v", err)
		}
		defer resp.Body.Close()

		// 解析响应
		var response map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
			return nil, fmt.Errorf("failed to decode response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("error response from server: %s", response["error"])
		}

		keys, ok := response["keys"].([]interface{})
		if !ok {
			return nil, fmt.Errorf("invalid response format for keys")
		}

		// 将interface{}类型的keys转换为[]string
		var resultKeys []string
		for _, key := range keys {
			if strKey, ok := key.(string); ok {
				resultKeys = append(resultKeys, strKey)
			} else {
				return nil, fmt.Errorf("invalid key format in response")
			}
		}

		return resultKeys, nil
	}

	// 如果lotus为假，调用本地函数
	return FindSubKeysById(id)
}

// 场景: xxx:yyy zzz:bbb  zzz:bbb xxx:yyy 把xxx(id)替换为newID 比如更换群号(会卡住)
func UpdateKeysWithNewID(id, newID string) error {
	if db == nil {
		return fmt.Errorf("旧数据库不存在: %s", DBName)
	}
	return db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(BucketName))
		if b == nil {
			return fmt.Errorf("bucket %s not found", BucketName)
		}

		// 临时存储需要更新的键和反向键
		keysToUpdate := make(map[string]string)

		// 查找所有以id开头的键
		err := b.ForEach(func(k, v []byte) error {
			key := string(k)
			if strings.HasPrefix(key, id+":") {
				value := string(v)
				keysToUpdate[key] = value
			}
			return nil
		})

		if err != nil {
			return err
		}

		// 更新找到的键和对应的反向键
		for key, reverseKey := range keysToUpdate {
			newKey := strings.Replace(key, id, newID, 1)

			// 获取原反向键的值
			reverseValueBytes := b.Get([]byte(reverseKey))
			if reverseValueBytes == nil {
				return fmt.Errorf("reverse key %s not found", reverseKey)
			}

			// 更新原键
			err := b.Delete([]byte(key))
			if err != nil {
				return err
			}
			err = b.Put([]byte(newKey), []byte(reverseKey))
			if err != nil {
				return err
			}

			// 更新反向键的值
			newReverseValue := strings.Replace(string(reverseValueBytes), id, newID, 1)
			err = b.Put([]byte(reverseKey), []byte(newReverseValue))
			if err != nil {
				return err
			}
		}

		return nil
	})
}

// StoreUserInfo 存储用户信息
func StoreUserInfo(rawID string, userInfo structs.FriendData) error {
	return configAndUserInfoDB().Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(UserInfoBucket))
		key := fmt.Sprintf("%s:%s", rawID, userInfo.UserID) // 创建复合键
		if v := b.Get([]byte(key)); v != nil {
			return fmt.Errorf("duplicate key: %s", key)
		}

		// 序列化用户信息作为值
		value, err := json.Marshal(userInfo)
		if err != nil {
			return fmt.Errorf("could not encode user info: %s", err)
		}

		// 存储键值对
		if err := b.Put([]byte(key), value); err != nil {
			return fmt.Errorf("could not store user info: %s", err)
		}
		return nil
	})
}

// ListAllUsers 返回数据库中所有用户的信息
func ListAllUsers() ([]structs.FriendData, error) {
	var users []structs.FriendData
	err := configAndUserInfoDB().View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(UserInfoBucket))
		if b == nil {
			return fmt.Errorf("bucket %s not found", UserInfoBucket)
		}

		// 遍历bucket中的所有键值对
		err := b.ForEach(func(key, value []byte) error {
			var user structs.FriendData
			if err := json.Unmarshal(value, &user); err != nil {
				log.Printf("Error unmarshaling user data: %v", err)
				return err
			}
			users = append(users, user)
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return users, nil
}

// ResolveOriginalID 将一个可能是虚拟ID的字符串解析为原始QQ官方OpenID。
// 如果 idStr 是纯数字（虚拟ID），则通过反向查询获取原始 OpenID；
// 如果不是数字或查询失败，则原样返回。
// 场景：QQ按钮 keyboard 中 specify_user_ids 可能使用了虚拟ID，
// 需要反向解析为QQ官方OpenID才能正常设置按钮权限。
func ResolveOriginalID(idStr string) string {
	// 尝试解析为 int64（判断是否为数字虚拟ID）
	virtualID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return idStr
	}

	// 优先通过逆向映射查询
	_, realID, err := RetrieveRealValuev2(virtualID)
	if err == nil && realID != "" {
		return realID
	}

	// 逆向映射找不到时，遍历 identityDB 的正向条目兜底：
	// 查找值等于 virtualID 的键（键格式为 uin:{OpenID}），此 OpenID 即为答案
	initNewDBs()
	_ = identityDB.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(IdentityBucketName))
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			if len(v) == 8 && binary.BigEndian.Uint64(v) == uint64(virtualID) {
				realID = stripUinPrefix(string(k))
				break
			}
		}
		return nil
	})
	if realID != "" {
		return realID
	}

	return idStr
}

// ResolveOriginalIDs 批量解析虚拟ID列表，将每个可能的虚拟ID替换为原始OpenID。
func ResolveOriginalIDs(ids []string) []string {
	result := make([]string, len(ids))
	for i, id := range ids {
		result[i] = ResolveOriginalID(id)
	}
	return result
}

// ResolveOriginalIDInText 将文本中所有疑似数字虚拟ID的片段尝试解析为原始OpenID。
// 适用于从按钮 action.data 或消息内容中提取ID的场景。
func ResolveOriginalIDInText(text string) string {
	// 按空格分割，尝试解析每个token
	tokens := strings.Fields(text)
	for i, token := range tokens {
		resolved := ResolveOriginalID(token)
		tokens[i] = resolved
	}
	return strings.Join(tokens, " ")
}

// ForceUnbindID 强制解绑指定 OpenID 的所有映射
//
// 用途：迁移期间双写导致 2 个虚拟 ID 指向同一 OpenID 时，按 OpenID 直接清理全部映射。
// 与 UpdateVirtualValue 的区别：UpdateVirtualValue 按"旧 row 值"定位，
// ForceUnbindID 直接按 OpenID 定位并清理全部——更适合批量清理重复映射。
//
// 入参 openID 支持两种形式：
//   - OpenID 字符串（推荐）：直接删正向 uin:<OpenID> + 扫删所有指向同一 OpenID 的逆向条目
//   - 虚拟 ID（row 值）：先通过逆向条目 uin:row-<N> 反查 OpenID，再按 OpenID 清理
//
// 清理动作：
//  1. 删除正向映射 uin:<OpenID>
//  2. 扫删所有指向同一 OpenID 的逆向条目 uin:row-*（新库）
//  3. 旧库若有，同步清理 row-* 逆向 + 正向 <OpenID>
//
// 返回：清理掉的逆向条目数（正向不计数），err 为查找/写入错误
//
// 解绑后该 OpenID 彻底无映射，下次 storeIdentity 会重新分配唯一虚拟 ID。
func ForceUnbindID(openIDOrRow string) (int, error) {
	if openIDOrRow == "" {
		return 0, fmt.Errorf("id 不能为空")
	}
	initNewDBs()

	// 判断入参是虚拟 ID（纯数字）还是 OpenID（32 位 hex 字符串）
	// 虚拟 ID：先通过逆向条目 uin:row-<N> 反查 OpenID
	resolvedOpenID := openIDOrRow
	if _, err := strconv.ParseInt(openIDOrRow, 10, 64); err == nil {
		// 入参是纯数字，视为虚拟 ID，反查 OpenID
		revKey := uinRowKey(openIDOrRow)
		_ = identityDB.View(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(IdentityBucketName))
			idBytes := b.Get([]byte(revKey))
			if idBytes != nil {
				resolvedOpenID = stripUinPrefix(string(idBytes))
			}
			return nil
		})
		if resolvedOpenID == openIDOrRow {
			// 新库查不到，回退旧库
			if hasOldDB() {
				_ = db.View(func(tx *bbolt.Tx) error {
					b := tx.Bucket([]byte(BucketName))
					idBytes := b.Get([]byte(fmt.Sprintf("row-%s", openIDOrRow)))
					if idBytes != nil {
						resolvedOpenID = stripUinPrefix(string(idBytes))
					}
					return nil
				})
			}
		}
		if resolvedOpenID == openIDOrRow {
			return 0, fmt.Errorf("虚拟 ID %s 未找到对应 OpenID", openIDOrRow)
		}
	}

	key := uinKey(resolvedOpenID)
	revPrefix := uinRowKey("")
	unboundCount := 0

	// 新库：删正向 + 扫删所有指向同一 OpenID 的逆向条目
	_ = identityDB.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(IdentityBucketName))
		// 删正向映射 uin:<OpenID>（不存在也无妨，幂等）
		b.Delete([]byte(key))
		// 扫删所有指向同一 OpenID 的重复逆向条目 uin:row-*
		c := b.Cursor()
		for k, v := c.Seek([]byte(revPrefix)); k != nil && strings.HasPrefix(string(k), revPrefix); k, v = c.Next() {
			if string(v) == string([]byte(key)) {
				b.Delete(k)
				unboundCount++
			}
		}
		return nil
	})

	// 旧库：同步清理（迁移期间双写残留）
	if hasOldDB() && !isMigrationComplete() {
		_ = db.Update(func(tx *bbolt.Tx) error {
			b := tx.Bucket([]byte(BucketName))
			// 删正向映射 <OpenID>（旧库格式无 uin: 前缀）
			b.Delete([]byte(resolvedOpenID))
			// 扫删所有指向同一 OpenID 的重复逆向条目 row-*
			c := b.Cursor()
			for k, v := c.Seek([]byte("row-")); k != nil && strings.HasPrefix(string(k), "row-"); k, v = c.Next() {
				if string(v) == string([]byte(resolvedOpenID)) {
					b.Delete(k)
				}
			}
			return nil
		})
	}

	return unboundCount, nil
}

// IdentityMapping 表示一条身份映射记录
type IdentityMapping struct {
	RealID    string `json:"real_id"`    // OpenID（去除 uin: 前缀）
	VirtualID int64  `json:"virtual_id"` // 虚拟数字 ID
	Username  string `json:"username"`   // 用户名缓存（可能为空）
}

// IdentitySnapshot 身份映射快照
type IdentitySnapshot struct {
	Mappings  []IdentityMapping `json:"mappings"`
	Count     int               `json:"count"`
	Timestamp int64             `json:"timestamp"` // 快照生成时间（Unix 时间戳）
}

// ListAllIdentities 一次性导出所有身份映射（OpenID <-> 虚拟 ID）
// 使用 bbolt MVCC 事务快照，确保数据一致性
func ListAllIdentities() (*IdentitySnapshot, error) {
	// 只在 identityDB 未初始化时才调用 initNewDBs()
	// 这样测试时可以预先设置 identityDB
	if identityDB == nil {
		initNewDBs()
	}

	ts := time.Now().Unix()
	var mappings []IdentityMapping

	err := identityDB.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(IdentityBucketName))
		if b == nil {
			return nil
		}

		return b.ForEach(func(k, v []byte) error {
			key := string(k)

			// 跳过非正向映射条目
			// 1. 反向映射（row- 或 uin:row- 前缀）
			if strings.HasPrefix(key, "row-") || strings.HasPrefix(key, "uin:row-") {
				return nil
			}
			// 2. 计数器
			if key == IdentityCounterKey || key == CounterKey {
				return nil
			}
			// 3. 迁移标记
			if key == migrationMarkerKey {
				return nil
			}
			// 4. 复合键（包含 :）
			if strings.Contains(key, ":") {
				return nil
			}

			// 只处理 value 长度为 8 字节的条目（正向映射：OpenID -> uint64 虚拟 ID）
			if len(v) != 8 {
				return nil
			}

			// 解析虚拟 ID
			virtualID := int64(binary.BigEndian.Uint64(v))

			// 去除 UIN 前缀得到纯 OpenID
			realID := stripUinPrefix(key)

			// 获取用户名缓存
			username := GetUserName(strconv.FormatInt(virtualID, 10))

			mappings = append(mappings, IdentityMapping{
				RealID:    realID,
				VirtualID: virtualID,
				Username:  username,
			})
			return nil
		})
	})

	if err != nil {
		return nil, fmt.Errorf("failed to list identities: %w", err)
	}

	return &IdentitySnapshot{
		Mappings:  mappings,
		Count:     len(mappings),
		Timestamp: ts,
	}, nil
}

// GroupMapping 表示一条群身份映射记录
type GroupMapping struct {
	VirtualID int64  `json:"virtual_id"` // 虚拟群 ID
	OpenID    string `json:"openid"`     // 群 OpenID
}

// ListAllGroups 枚举所有群身份（只读）。
// ids 桶为群/用户共用、自身无法区分；群身份以 config 桶的 <id>:type=group 标记为准：
// 单事务 View 扫描 config 桶中 ":type" 后缀且值为 "group" 的键，再在同一事务内于
// ids 桶双向解析虚拟群 ID ↔ 群 OpenID：数字标记按逆向条目反查 OpenID，非数字标记
// 即群 OpenID 本身按正向条目取虚拟 ID；标记解析不出完整映射（历史残留）则跳过。
// 口径与 /get_group_list 所用 FindKeysBySubAndType 相近但不相同：此处后缀硬编码
// ":type"（后者由调用方传 "type"，宽松匹配），库源仅读新库 identityDB（后者经
// configAndUserInfoDB() 迁移期可能回退旧库）——标记扫描与 ids 解析须在同一只读
// 快照内完成，故不拆分事务。群名无本地缓存，调用方置空串。
func ListAllGroups() ([]GroupMapping, error) {
	// 只在 identityDB 未初始化时才调用 initNewDBs()
	// 这样测试时可以预先设置 identityDB
	if identityDB == nil {
		initNewDBs()
	}

	var groups []GroupMapping
	err := identityDB.View(func(tx *bbolt.Tx) error {
		cb := tx.Bucket([]byte(ConfigBucket))
		if cb == nil {
			return fmt.Errorf("bucket %s not found", ConfigBucket)
		}
		ib := tx.Bucket([]byte(IdentityBucketName))
		if ib == nil {
			return fmt.Errorf("bucket %s not found", IdentityBucketName)
		}

		return cb.ForEach(func(k, v []byte) error {
			key := string(k)
			if !strings.HasSuffix(key, ":type") || string(v) != "group" {
				return nil
			}
			// 标记键格式 <id>:type，id 为虚拟群 ID（数字）或群 OpenID
			id := strings.Split(key, ":")[0]
			if id == "" {
				return nil
			}

			var group GroupMapping
			if virtualID, parseErr := strconv.ParseInt(id, 10, 64); parseErr == nil {
				// 数字标记：经逆向条目 uin:row-<N> 反查群 OpenID（值为正向键）
				if fwd := ib.Get([]byte(uinRowKey(id))); fwd != nil {
					group = GroupMapping{VirtualID: virtualID, OpenID: stripUinPrefix(string(fwd))}
				}
			} else if fwd := ib.Get([]byte(uinKey(id))); fwd != nil && len(fwd) == 8 {
				// 非数字标记即群 OpenID：正向条目取虚拟群 ID
				group = GroupMapping{VirtualID: int64(binary.BigEndian.Uint64(fwd)), OpenID: id}
			}
			if group.OpenID == "" {
				return nil
			}
			groups = append(groups, group)
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list groups: %w", err)
	}
	return groups, nil
}
