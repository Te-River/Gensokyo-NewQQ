package webui

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/google/uuid"
	"go.etcd.io/bbolt"
)

const (
	DBName          = "cookie.db"
	CookieBucket    = "cookies"
	ExpirationKey   = "expiration"
	ExpirationHours = 24 // Cookie 有效期为24小时
)

var db *bbolt.DB
var ErrCookieNotFound = errors.New("cookie not found")
var ErrCookieExpired = errors.New("cookie has expired")

func InitializeDB() {
	var err error
	db, err = bbolt.Open(DBName, 0600, nil)
	if err != nil {
		log.Fatalf("Error opening DB: %v", err)
	}

	db.Update(func(tx *bbolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists([]byte(CookieBucket))
		return err
	})
}

func CloseDB() {
	db.Close()
}

func GenerateCookie() (string, error) {
	if db == nil {
		return "", fmt.Errorf("cookie database is not initialized")
	}
	cookie := uuid.New().String()
	expiration := time.Now().Add(ExpirationHours * time.Hour).Unix()

	err := db.Update(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket([]byte(CookieBucket))
		if err := bucket.Put([]byte(cookie), intToBytes(expiration)); err != nil {
			return err
		}
		return nil
	})

	if err != nil {
		return "", err
	}

	return cookie, nil
}

func ValidateCookie(cookie string) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("cookie database is not initialized")
	}
	isValid := false
	err := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket([]byte(CookieBucket))
		expBytes := bucket.Get([]byte(cookie))
		if expBytes == nil {
			return ErrCookieNotFound
		}

		expiration := bytesToInt(expBytes)
		if time.Now().Unix() > expiration {
			return ErrCookieExpired
		}

		isValid = true
		return nil
	})

	return isValid, err
}

// RevokeCookie 删除指定登录 cookie（注销会话）；键不存在时视为已撤销。
func RevokeCookie(value string) error {
	if db == nil {
		return fmt.Errorf("cookie database is not initialized")
	}
	return db.Update(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket([]byte(CookieBucket))
		if bucket == nil {
			return fmt.Errorf("cookie bucket is not initialized")
		}
		if err := bucket.Delete([]byte(value)); err != nil {
			return fmt.Errorf("revoke cookie: %w", err)
		}
		return nil
	})
}

// RevokeAllCookies 清空 cookies bucket，返回被撤销的 cookie 数。
func RevokeAllCookies() (int, error) {
	if db == nil {
		return 0, fmt.Errorf("cookie database is not initialized")
	}
	revoked := 0
	err := db.Update(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket([]byte(CookieBucket))
		if bucket == nil {
			return fmt.Errorf("cookie bucket is not initialized")
		}
		var keys [][]byte
		c := bucket.Cursor()
		for k, _ := c.First(); k != nil; k, _ = c.Next() {
			keys = append(keys, append([]byte(nil), k...))
		}
		for _, k := range keys {
			if err := bucket.Delete(k); err != nil {
				return fmt.Errorf("revoke all cookies: %w", err)
			}
		}
		revoked = len(keys)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return revoked, nil
}

// ListActiveCookies 统计 bucket 中尚未过期的登录 cookie 数。
func ListActiveCookies() (int, error) {
	if db == nil {
		return 0, fmt.Errorf("cookie database is not initialized")
	}
	now := time.Now().Unix()
	active := 0
	err := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket([]byte(CookieBucket))
		if bucket == nil {
			return fmt.Errorf("cookie bucket is not initialized")
		}
		c := bucket.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			if len(v) == 8 && bytesToInt(v) >= now {
				active++
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return active, nil
}

func intToBytes(n int64) []byte {
	bytes := make([]byte, 8)
	binary.BigEndian.PutUint64(bytes, uint64(n))
	return bytes
}

func bytesToInt(b []byte) int64 {
	return int64(binary.BigEndian.Uint64(b))
}
