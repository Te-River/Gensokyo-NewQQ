// QQ 官方图床（oss_type=7）——复用平台素材管理链（prepare→PUT→complete，
// 见 handlers/media_asset.go 的 mediaImageUploadFlow），返回 qqbot-media:// 引用。
package imagehosting

import "errors"

// qqOfficialUploader 由接线方（main.go）注入的 QQ 官方上传通道：
// 素材链依赖 apiv2 与 handlers 的素材管理实现，imagehosting 不能反向依赖上层包。
var qqOfficialUploader func(data []byte, filename string) (string, error)

// SetQQOfficialUploader 注册 QQ 官方图床上传通道（apiv2 就绪后调用；传 nil 表示未就绪）。
func SetQQOfficialUploader(fn func(data []byte, filename string) (string, error)) {
	qqOfficialUploader = fn
}

func tryQQOfficial(data []byte, filename string) (string, error) {
	if qqOfficialUploader == nil {
		return "", errors.New("QQ官方图床未就绪：未注入官方上传通道（apiv2/素材链）")
	}
	return qqOfficialUploader(data, filename)
}
