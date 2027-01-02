package config

import (
	"fmt"
	"strings"

	"github.com/hoshinonyaruko/gensokyo/structs"
)

// 获取GetAliyunAudit的值
func GetAliyunAudit() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to AliyunAudit value.")
		return false
	}
	return instance.Settings.AliyunAudit
}

// GetImageHostingCOS 获取 COS 图床配置
func GetImageHostingCOS() structs.ImageHostingCOS {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return structs.ImageHostingCOS{}
	}
	return instance.Settings.COS
}

// GetImageHostingBilibili 获取 Bilibili 图床配置
func GetImageHostingBilibili() structs.ImageHostingBilibili {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return structs.ImageHostingBilibili{}
	}
	return instance.Settings.Bilibili
}

// GetAliyunAccessKeyId 获取阿里云OSS的AccessKeyId
func GetAliyunAccessKeyId() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get AliyunAccessKeyId.")
		return ""
	}
	return instance.Settings.AliyunAccessKeyId
}

// GetAliyunAccessKeySecret 获取阿里云OSS的AccessKeySecret
func GetAliyunAccessKeySecret() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get AliyunAccessKeySecret.")
		return ""
	}
	return instance.Settings.AliyunAccessKeySecret
}

// GetAliyunBucketName 获取阿里云OSS的AliyunBucketName
func GetAliyunBucketName() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get AliyunBucketName.")
		return ""
	}
	return instance.Settings.AliyunBucketName
}

// GetImageHostingXingye 获取 星野 图床配置
func GetImageHostingXingye() structs.ImageHostingSimple {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return structs.ImageHostingSimple{}
	}
	return instance.Settings.Xingye
}

// GetImageHostingNature 获取 Nature 图床配置
func GetImageHostingNature() structs.ImageHostingSimple {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return structs.ImageHostingSimple{}
	}
	return instance.Settings.Nature
}

// ---------- 图床配置 ----------

// GetImageHostingQQChannel 获取 QQ频道 图床配置
func GetImageHostingQQChannel() structs.ImageHostingQQChannel {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return structs.ImageHostingQQChannel{}
	}
	return instance.Settings.QQChannel
}

// GetImageHostingQQChannelToken 获取 QQ频道 图床的 Authorization token
func GetImageHostingQQChannelToken() string {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return ""
	}
	return instance.Settings.QQChannel.Token
}

// GetImageHostingUkaka 获取 Ukaka 图床配置
func GetImageHostingUkaka() structs.ImageHostingSimple {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return structs.ImageHostingSimple{}
	}
	return instance.Settings.Ukaka
}

// GetRegionID 从 AliyunEndpoint 获取 regionId
func GetRegionID() string {
	endpoint := GetAliyunEndpoint()
	if endpoint == "" {
		return ""
	}

	// 去除协议头（如 "https://"）
	endpoint = strings.TrimPrefix(endpoint, "http://")
	endpoint = strings.TrimPrefix(endpoint, "https://")

	// 将 endpoint 按照 "." 分割
	parts := strings.Split(endpoint, ".")
	if len(parts) >= 2 {
		// 第一部分应该是包含 regionId 的信息（例如 "oss-cn-hangzhou"）
		regionInfo := parts[0]
		// 进一步提取 regionId
		regionParts := strings.SplitN(regionInfo, "-", 3)
		if len(regionParts) >= 3 {
			// 返回 "cn-hangzhou" 部分
			return regionParts[1] + "-" + regionParts[2]
		}
	}
	return ""
}

// 获取GetTencentAudit的值
func GetTencentAudit() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to TencentAudit value.")
		return false
	}
	return instance.Settings.TencentAudit
}

// 获取 Oss 模式
func GetOssType() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get ExtraPicAuditingType version.")
		return 0
	}
	return instance.Settings.OssType
}

// oss_type 枚举值（仅控制图片上传路径）
const (
	OssTypeLocal      = 0
	OssTypeTencent    = 1
	OssTypeBaidu      = 2
	OssTypeAliyun     = 3
	OssTypeCOS        = 4
	OssTypeBilibili   = 5
	OssTypeQQChannel  = 6
	OssTypeQQOfficial = 7
	OssTypeUkaka      = 8
	OssTypeXingye     = 9
	OssTypeNature     = 10
)

// GetTencentBucketURL 获取 TencentBucketURL
func GetTencentBucketURL() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get TencentBucketURL.")
		return ""
	}

	bucketName := instance.Settings.TencentBucketName
	bucketRegion := instance.Settings.TencentBucketRegion

	// 构建并返回URL
	if bucketName == "" || bucketRegion == "" {
		fmt.Println("Warning: Tencent bucket name or region is not configured.")
		return ""
	}

	return fmt.Sprintf("https://%s.cos.%s.myqcloud.com", bucketName, bucketRegion)
}

// GetTencentCosSecretid 获取 TencentCosSecretid
func GetTencentCosSecretid() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get TencentCosSecretid.")
		return ""
	}
	return instance.Settings.TencentCosSecretid
}

// GetTencentSecretKey 获取 TencentSecretKey
func GetTencentSecretKey() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get TencentSecretKey.")
		return ""
	}
	return instance.Settings.TencentSecretKey
}

// 获取BaiduBCESK
func GetBaiduBCESK() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get BaiduBCESK.")
		return ""
	}
	return instance.Settings.BaiduBCESK
}

// 获取BaiduAudit
func GetBaiduAudit() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get BaiduAudit.")
		return 0
	}
	return instance.Settings.BaiduAudit
}

// 获取阿里云的oss地址 外网的
func GetAliyunEndpoint() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get AliyunEndpoint.")
		return ""
	}
	return instance.Settings.AliyunEndpoint
}

// GetOssTypeName 返回 oss_type 的可读名称
func GetOssTypeName(t int) string {
	switch t {
	case OssTypeLocal:
		return "local"
	case OssTypeTencent:
		return "tencent_cos"
	case OssTypeBaidu:
		return "baidu_bos"
	case OssTypeAliyun:
		return "aliyun_oss"
	case OssTypeCOS:
		return "cos"
	case OssTypeBilibili:
		return "bilibili"
	case OssTypeQQChannel:
		return "qq_channel"
	case OssTypeQQOfficial:
		return "qq_official"
	case OssTypeUkaka:
		return "ukaka"
	case OssTypeXingye:
		return "xingye"
	case OssTypeNature:
		return "nature"
	default:
		return "unknown"
	}
}

// 获取BaiduBOSBucketName
func GetBaiduBOSBucketName() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get BaiduBOSBucketName.")
		return ""
	}
	return instance.Settings.BaiduBOSBucketName
}

// 获取BaiduBCEAK
func GetBaiduBCEAK() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get BaiduBCEAK.")
		return ""
	}
	return instance.Settings.BaiduBCEAK
}
