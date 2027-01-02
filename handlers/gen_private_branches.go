package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"

	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/images"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/hoshinonyaruko/gensokyo/silk"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
)

// 本文件由 generatePrivateMessage（send_private_msg_gen.go）逐字抽取而来：
// 每个 if/else-if 媒体分支体原样搬移为独立函数，分发条件与顺序保持不变。
// 行为零变化（P3-S2），对外回执由 OutboundGolden 黄金 parity 逐字节核验。

// local_image 分支
func buildPrivateLocalImage(id string, eventid string, imageURLs []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// 从本地路径读取图片
	// 安全校验：防止路径穿越
	safePath, err := safeLocalPath(imageURLs[0], ".")
	if err != nil {
		mylog.Printf("安全校验失败，跳过本地图片: %v", err)
		return nil
	}
	imageData, err := os.ReadFile(safePath)
	if err != nil {
		// 读入文件失败
		mylog.Printf("Error reading the image from path %s: %v", imageURLs[0], err)
		// 返回文本信息，提示图片文件不存在
		return &dto.MessageToCreate{
			Content: "错误: 图片文件不存在",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	// 首先压缩图片 默认不压缩
	compressedData, err := images.CompressSingleImage(imageData)
	if err != nil {
		mylog.Printf("Error compressing image: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 压缩图片失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}

	// base64编码
	base64Encoded := base64.StdEncoding.EncodeToString(compressedData)

	// 直接 base64 上传到 QQ CDN
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 1, false, "", userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error messageToCreate: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传图片失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	return messageToCreate
}

// local_record 分支
func buildPrivateLocalRecord(id string, eventid string, RecordURLs []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// 从本地路径读取语音
	// 安全校验：防止路径穿越
	safePath, err := safeLocalPath(RecordURLs[0], ".")
	if err != nil {
		mylog.Printf("安全校验失败，跳过本地语音: %v", err)
		return nil
	}
	RecordData, err := os.ReadFile(safePath)
	if err != nil {
		// 读入文件失败
		mylog.Printf("Error reading the record from path %s: %v", RecordURLs[0], err)
		// 返回文本信息，提示语音文件不存在
		return &dto.MessageToCreate{
			Content: "错误: 语音文件不存在",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	//判断并转码
	if !silk.IsAMRorSILK(RecordData) {
		mt, ok := silk.CheckAudio(bytes.NewReader(RecordData))
		if !ok {
			mylog.Errorf("voice type error: %s", mt)
			return nil
		}
		RecordData = silk.EncoderSilk(RecordData)
		mylog.Printf("音频转码ing")
	}

	if RecordData == nil || len(RecordData) == 0 {
		mylog.Errorf("语音转码失败，返回空数据")
		return &dto.MessageToCreate{
			Content: "错误: 语音转码失败，请检查 ffmpeg 是否安装",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}

	base64Encoded := base64.StdEncoding.EncodeToString(RecordData)
	// 语音直接 base64 上传到 QQ CDN，不需要本地图床中转
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 3, false, "", userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error messageToCreate: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传语音失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	return messageToCreate
}

// url_image 分支
func buildPrivateURLImage(id string, eventid string, imageURLs []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	var newpiclink string
	if config.GetUrlPicTransfer() {
		// 从URL下载图片
		imageURL := "http://" + imageURLs[0]
		if !isLocalUrl(imageURL) {
			mylog.Printf("SSRF 阻止: 目标地址为私有地址: http://%s", imageURLs[0])
			return nil
		}
		resp, err := httpClient.Get(imageURL)
		if err != nil {
			mylog.Printf("Error downloading the image: %v", err)
			return &dto.MessageToCreate{
				Content: "错误: 下载图片失败",
				MsgID:   id,
				EventID: eventid,
				MsgSeq:  msgseq,
				MsgType: 0, // 默认文本类型
			}
		}
		defer resp.Body.Close()

		// 读取图片数据
		imageData, err := io.ReadAll(resp.Body)
		if err != nil {
			mylog.Printf("Error reading the image data: %v", err)
			return &dto.MessageToCreate{
				Content: "错误: 读取图片数据失败",
				MsgID:   id,
				EventID: eventid,
				MsgSeq:  msgseq,
				MsgType: 0,
			}
		}

		// 转换为base64
		base64Encoded := base64.StdEncoding.EncodeToString(imageData)

		// 直接 base64 上传到 QQ CDN
		messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 1, false, "", userid, id, msgseq, apiv2)
		if err != nil {
			mylog.Printf("Error messageToCreate: %v", err)
			return &dto.MessageToCreate{
				Content: "错误: 上传图片失败",
				MsgID:   id,
				EventID: eventid,
				MsgSeq:  msgseq,
				MsgType: 0, // 默认文本类型
			}
		}
		return messageToCreate
	} else {
		newpiclink = "http://" + imageURLs[0]
	}

	// 发链接图片
	return &dto.RichMediaMessage{
		EventID:    id,
		FileType:   1,          // 1代表图片
		URL:        newpiclink, // 新图片链接
		Content:    "",         // 这个字段文档没有了
		SrvSendMsg: false,
	}
}

// url_images 分支
func buildPrivateURLImages(id string, eventid string, imageURLs []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	var newpiclink string
	if config.GetUrlPicTransfer() {
		// 从URL下载图片
		imageURL := "https://" + imageURLs[0]
		if !isLocalUrl(imageURL) {
			mylog.Printf("SSRF 阻止: 目标地址为私有地址: https://%s", imageURLs[0])
			return nil
		}
		resp, err := httpClient.Get(imageURL)
		if err != nil {
			mylog.Printf("Error downloading the image: %v", err)
			return &dto.MessageToCreate{
				Content: "错误: 下载图片失败",
				MsgID:   id,
				EventID: eventid,
				MsgSeq:  msgseq,
				MsgType: 0, // 默认文本类型
			}
		}
		defer resp.Body.Close()

		// 读取图片数据
		imageData, err := io.ReadAll(resp.Body)
		if err != nil {
			mylog.Printf("Error reading the image data: %v", err)
			return &dto.MessageToCreate{
				Content: "错误: 读取图片数据失败",
				MsgID:   id,
				EventID: eventid,
				MsgSeq:  msgseq,
				MsgType: 0,
			}
		}

		// 转换为base64
		base64Encoded := base64.StdEncoding.EncodeToString(imageData)

		// 直接 base64 上传到 QQ CDN
		messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 1, false, "", userid, id, msgseq, apiv2)
		if err != nil {
			mylog.Printf("Error messageToCreate: %v", err)
			return &dto.MessageToCreate{
				Content: "错误: 上传图片失败",
				MsgID:   id,
				EventID: eventid,
				MsgSeq:  msgseq,
				MsgType: 0, // 默认文本类型
			}
		}
		return messageToCreate
	} else {
		newpiclink = "https://" + imageURLs[0]
	}

	// 发链接图片
	return &dto.RichMediaMessage{
		EventID:    id,
		FileType:   1,          // 1代表图片
		URL:        newpiclink, // 新图片链接
		Content:    "",         // 这个字段文档没有了
		SrvSendMsg: false,
	}
}

// base64_record 分支
func buildPrivateBase64Record(id string, eventid string, base64URLs []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// 适配base64 slik
	// 解码base64语音数据
	fileRecordData, err := base64.StdEncoding.DecodeString(base64URLs[0])
	if err != nil {
		mylog.Printf("failed to decode base64 record: %v", err)
		return nil
	}
	//判断并转码
	if !silk.IsAMRorSILK(fileRecordData) {
		mt, ok := silk.CheckAudio(bytes.NewReader(fileRecordData))
		if !ok {
			mylog.Errorf("voice type error: %s", mt)
			return nil
		}
		fileRecordData = silk.EncoderSilk(fileRecordData)
		mylog.Printf("音频转码ing")
	}
	if len(fileRecordData) == 0 {
		mylog.Errorf("语音转码失败，返回空数据")
		return &dto.MessageToCreate{
			Content: "错误: 语音转码失败，请检查 ffmpeg 是否安装",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	base64Encoded := base64.StdEncoding.EncodeToString(fileRecordData)
	// 语音直接 base64 上传到 QQ CDN，不需要本地图床中转
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 3, false, "", userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error messageToCreate: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传语音失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	return messageToCreate
}

// url_record 分支
func buildPrivateURLRecord(id string, eventid string, recordURLs []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// 从URL下载语音
	recordURL := "http://" + recordURLs[0]
	if !isLocalUrl(recordURL) {
		mylog.Printf("SSRF 阻止: 目标地址为私有地址: http://%s", recordURLs[0])
		return nil
	}
	resp, err := httpClient.Get(recordURL)
	if err != nil {
		mylog.Printf("Error downloading the record: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 下载语音失败",
			MsgID:   id,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	defer resp.Body.Close()

	// 读取语音数据
	recordData, err := io.ReadAll(resp.Body)
	if err != nil {
		mylog.Printf("Error reading the record data: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 读取语音数据失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0,
		}
	}
	//判断并转码
	if !silk.IsAMRorSILK(recordData) {
		mt, ok := silk.CheckAudio(bytes.NewReader(recordData))
		if !ok {
			mylog.Errorf("voice type error: %s", mt)
			return nil
		}
		recordData = silk.EncoderSilk(recordData)
		mylog.Printf("音频转码ing")
	}
	base64Encoded := base64.StdEncoding.EncodeToString(recordData)
	// 语音直接 base64 上传到 QQ CDN，不需要本地图床中转
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 3, false, "", userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error messageToCreate: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传语音失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	return messageToCreate
}

// url_records 分支
func buildPrivateURLRecords(id string, eventid string, recordURLs []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// 从URL下载语音
	recordURL := "https://" + recordURLs[0]
	if !isLocalUrl(recordURL) {
		mylog.Printf("SSRF 阻止: 目标地址为私有地址: https://%s", recordURLs[0])
		return nil
	}
	resp, err := httpClient.Get(recordURL)
	if err != nil {
		mylog.Printf("Error downloading the record: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 下载语音失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	defer resp.Body.Close()

	// 读取语音数据
	recordData, err := io.ReadAll(resp.Body)
	if err != nil {
		mylog.Printf("Error reading the record data: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 读取语音数据失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0,
		}
	}
	//判断并转码
	if !silk.IsAMRorSILK(recordData) {
		mt, ok := silk.CheckAudio(bytes.NewReader(recordData))
		if !ok {
			mylog.Errorf("voice type error: %s", mt)
			return nil
		}
		recordData = silk.EncoderSilk(recordData)
		mylog.Printf("音频转码ing")
	}
	base64Encoded := base64.StdEncoding.EncodeToString(recordData)
	// 语音直接 base64 上传到 QQ CDN，不需要本地图床中转
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 3, false, "", userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error messageToCreate: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传语音失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	return messageToCreate
}

// base64_image 分支
func buildPrivateBase64Image(id string, eventid string, base64Image []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// todo 适配base64图片
	//因为QQ群没有 form方式上传,所以在gensokyo内置了图床,需公网,或以lotus方式连接位于公网的gensokyo
	//要正确的开放对应的端口和设置正确的ip地址在config,这对于一般用户是有一些难度的
	// 解码base64图片数据
	fileImageData, err := base64.StdEncoding.DecodeString(base64Image[0])
	if err != nil {
		mylog.Printf("failed to decode base64 image: %v", err)
		return nil
	}

	// 首先压缩图片 默认不压缩
	compressedData, err := images.CompressSingleImage(fileImageData)
	if err != nil {
		mylog.Printf("Error compressing image: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 压缩图片失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}

	base64Encoded := base64.StdEncoding.EncodeToString(compressedData)
	// 直接 base64 上传到 QQ CDN
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 1, false, "", userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error messageToCreate: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传图片失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0, // 默认文本类型
		}
	}
	return messageToCreate
}

// markdown 分支
func buildPrivateMarkdown(id string, eventid string, mdContent []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// 解码base64 markdown数据
	mdData, err := base64.StdEncoding.DecodeString(mdContent[0])
	if err != nil {
		mylog.Printf("failed to decode base64 md: %v", err)
		return nil
	}
	markdown, keyboard, err := parseMDData(mdData)
	if err != nil {
		mylog.Printf("failed to parseMDData: %v", err)
		return nil
	}

	// 替换 keyboard 中 __USER_ID__ 占位符为实际用户 OpenID；
	// 本函数只构造 C2C 单聊消息，按钮权限同步统一转为 type=2（所有人）
	if keyboard != nil {
		userOpenID := idmap.ResolveOriginalID(userid)
		ResolvePlaceholderUserIDs(keyboard, userOpenID)
		NormalizeC2CKeyboardPermission(keyboard)
	}

	// 将 markdown 内容中的 CQ at 码转换为 QQ @ 语法
	if markdown != nil && markdown.Content != "" {
		markdown.Content = ResolveMarkdownAtMentions(markdown.Content)
		markdown.Content = ResolveMarkdownImages(markdown.Content, apiv2)
	}

	// 处理 keyboard 按钮中的本地图片路径
	if keyboard != nil {
		ResolveKeyboardImages(keyboard, apiv2)
	}

	return &dto.MessageToCreate{
		Content:  "",
		MsgID:    id,
		EventID:  eventid,
		MsgSeq:   msgseq,
		Markdown: markdown,
		Keyboard: keyboard,
		MsgType:  2,
	}
}

// qqmusic 分支
func buildPrivateQQMusic(id string, eventid string, qqmusic []string, msgseq int) interface{} {
	// 转换qq音乐id到一个md
	music_id := qqmusic[0]
	markdown, keyboard, err := parseQQMuiscMDData(music_id)
	if err != nil {
		mylog.Printf("failed to parseMDData: %v", err)
		return nil
	}
	if markdown != nil {
		return &dto.MessageToCreate{
			Content:  "",
			MsgID:    id,
			EventID:  eventid,
			MsgSeq:   msgseq,
			Markdown: markdown,
			Keyboard: keyboard,
			MsgType:  2,
		}
	} else {
		return &dto.MessageToCreate{
			Content:  "",
			MsgID:    id,
			EventID:  eventid,
			MsgSeq:   msgseq,
			Keyboard: keyboard,
			MsgType:  2,
		}
	}
}

// url_video 分支
func buildPrivateURLVideo(id string, videoURL []string) interface{} {
	newvideolink := "http://" + videoURL[0]
	// SSRF 防护：检查是否为私有地址
	if !isLocalUrl(newvideolink) {
		mylog.Printf("SSRF 阻止: 目标地址为私有地址: %s", newvideolink)
		return nil
	}
	// 发链接视频 http
	return &dto.RichMediaMessage{
		EventID:    id,
		FileType:   2,            // 2代表视频
		URL:        newvideolink, // 新图片链接
		Content:    "",           // 这个字段文档没有了
		SrvSendMsg: false,
	}
}

// url_videos 分支
func buildPrivateURLVideos(id string, videoURLs []string) interface{} {
	newvideolink := "https://" + videoURLs[0]
	// SSRF 防护：检查是否为私有地址
	if !isLocalUrl(newvideolink) {
		mylog.Printf("SSRF 阻止: 目标地址为私有地址: %s", newvideolink)
		return nil
	}
	// 发链接视频 https
	return &dto.RichMediaMessage{
		EventID:    id,
		FileType:   2,            // 2代表视频
		URL:        newvideolink, // 新图片链接
		Content:    "",           // 这个字段文档没有了
		SrvSendMsg: false,
	}
}

// base64_video 分支
func buildPrivateBase64Video(id string, eventid string, base64Videos []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// base64 视频数据上传到 QQ CDN（FileType=2 视频）
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Videos[0], eventid, 2, false, "", userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error uploading base64 video: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传视频失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0,
		}
	}
	return messageToCreate
}

// local_video 分支
func buildPrivateLocalVideo(id string, eventid string, localVideos []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// 从本地路径读取视频并 base64 上传到 QQ CDN
	safePath, err := safeLocalPath(localVideos[0], ".")
	if err != nil {
		mylog.Printf("安全校验失败，跳过本地视频: %v", err)
		return nil
	}
	videoData, err := os.ReadFile(safePath)
	if err != nil {
		mylog.Printf("Error reading the video from path %s: %v", localVideos[0], err)
		return &dto.MessageToCreate{
			Content: "错误: 视频文件不存在",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0,
		}
	}
	base64Encoded := base64.StdEncoding.EncodeToString(videoData)
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 2, false, "", userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error uploading local video: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传视频失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0,
		}
	}
	return messageToCreate
}

// local_file 分支
func buildPrivateLocalFile(id string, eventid string, fileURLs []string, foundItems map[string][]string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// 从本地路径读取文件
	// 安全校验：防止路径穿越
	safePath, err := safeLocalPath(fileURLs[0], ".")
	if err != nil {
		mylog.Printf("安全校验失败，跳过本地文件: %v", err)
		return nil
	}
	fileData, err := os.ReadFile(safePath)
	if err != nil {
		mylog.Printf("Error reading the file from path %s: %v", fileURLs[0], err)
		return &dto.MessageToCreate{
			Content: "错误: 文件不存在",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0,
		}
	}
	// 提取文件名，优先使用 file_name 参数，否则自动从路径提取
	fileName := ""
	if fns, ok := foundItems["file_name"]; ok && len(fns) > 0 && fns[0] != "" {
		fileName = fns[0]
	} else {
		fileName = filepath.Base(fileURLs[0])
	}
	// base64编码
	base64Encoded := base64.StdEncoding.EncodeToString(fileData)
	// 直接 base64 上传文件到 QQ CDN，文件名作为 content 传递
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Encoded, eventid, 4, false, fileName, userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error uploading file: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传文件失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0,
		}
	}
	return messageToCreate
}

// url_file 分支
func buildPrivateURLFile(id string, fileURLs []string, foundItems map[string][]string) interface{} {
	// 提取文件名，优先使用 file_name 参数，否则自动从 URL 提取
	fileName := ""
	if fns, ok := foundItems["file_name"]; ok && len(fns) > 0 && fns[0] != "" {
		fileName = fns[0]
	} else {
		fileName = filepath.Base(fileURLs[0])
		if fileName == "." || fileName == "/" {
			fileName = ""
		}
	}
	// 发链接文件 http
	return &dto.RichMediaMessage{
		EventID:    id,
		FileType:   4, // 4代表文件
		URL:        "http://" + fileURLs[0],
		Content:    fileName,
		FileName:   fileName,
		SrvSendMsg: false,
	}
}

// url_files 分支
func buildPrivateURLFiles(id string, fileURLs []string, foundItems map[string][]string) interface{} {
	// 提取文件名，优先使用 file_name 参数，否则自动从 URL 提取
	fileName := ""
	if fns, ok := foundItems["file_name"]; ok && len(fns) > 0 && fns[0] != "" {
		fileName = fns[0]
	} else {
		fileName = filepath.Base(fileURLs[0])
		if fileName == "." || fileName == "/" {
			fileName = ""
		}
	}
	// 发链接文件 https
	return &dto.RichMediaMessage{
		EventID:    id,
		FileType:   4, // 4代表文件
		URL:        "https://" + fileURLs[0],
		Content:    fileName,
		FileName:   fileName,
		SrvSendMsg: false,
	}
}

// base64_file 分支
func buildPrivateBase64File(id string, eventid string, base64Files []string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	// base64文件数据上传到 QQ CDN
	messageToCreate, err := createAndUploadMediaMessagePrivate(context.TODO(), base64Files[0], eventid, 4, false, "", userid, id, msgseq, apiv2)
	if err != nil {
		mylog.Printf("Error uploading base64 file: %v", err)
		return &dto.MessageToCreate{
			Content: "错误: 上传文件失败",
			MsgID:   id,
			EventID: eventid,
			MsgSeq:  msgseq,
			MsgType: 0,
		}
	}
	return messageToCreate
}

// unknown_image 分支
func buildPrivateUnknownImage(id string, unknownImages []string) interface{} {
	// 无前缀图片，尝试作为 URL 处理
	mylog.Printf("unknown_image 作为 URL 图片尝试发送: %s", unknownImages[0])
	safeURL, blocked := normalizeAndCheckSSRF(unknownImages[0])
	if blocked {
		mylog.Printf("SSRF 阻止: unknown_image 目标地址不安全: %s", unknownImages[0])
		return nil
	}
	return &dto.RichMediaMessage{
		EventID:    id,
		FileType:   1,
		URL:        safeURL,
		Content:    "",
		SrvSendMsg: false,
	}
}

// unknown_record 分支
func buildPrivateUnknownRecord(id string, unknownRecords []string) interface{} {
	// 无前缀语音，尝试作为 URL 处理
	mylog.Printf("unknown_record 作为 URL 语音尝试发送: %s", unknownRecords[0])
	safeURL, blocked := normalizeAndCheckSSRF(unknownRecords[0])
	if blocked {
		mylog.Printf("SSRF 阻止: unknown_record 目标地址不安全: %s", unknownRecords[0])
		return nil
	}
	return &dto.RichMediaMessage{
		EventID:    id,
		FileType:   3,
		URL:        safeURL,
		Content:    "",
		SrvSendMsg: false,
	}
}

// unknown_file 分支
func buildPrivateUnknownFile(id string, unknownFiles []string, foundItems map[string][]string) interface{} {
	// 无前缀文件，尝试作为 URL 处理
	fileName := ""
	if fns, ok := foundItems["file_name"]; ok && len(fns) > 0 && fns[0] != "" {
		fileName = fns[0]
	}
	mylog.Printf("unknown_file 作为 URL 文件尝试发送: %s", unknownFiles[0])
	safeURL, blocked := normalizeAndCheckSSRF(unknownFiles[0])
	if blocked {
		mylog.Printf("SSRF 阻止: unknown_file 目标地址不安全: %s", unknownFiles[0])
		return nil
	}
	return &dto.RichMediaMessage{
		EventID:    id,
		FileType:   4,
		URL:        safeURL,
		Content:    fileName,
		FileName:   fileName,
		SrvSendMsg: false,
	}
}

// else 文本分支
func buildPrivateText(id string, eventid string, messageText string, msgseq int) interface{} {
	// 返回文本信息
	return &dto.MessageToCreate{
		Content: messageText,
		MsgID:   id,
		EventID: eventid,
		MsgSeq:  msgseq,
		MsgType: 0, // 默认文本类型
	}
}
