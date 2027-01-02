package handlers

import (
	"github.com/tencent-connect/botgo/openapi"
)

// 上传富媒体信息
func generatePrivateMessage(id string, eventid string, foundItems map[string][]string, messageText string, msgseq int, apiv2 openapi.OpenAPI, userid string) interface{} {
	if imageURLs, ok := foundItems["local_image"]; ok && len(imageURLs) > 0 {
		return buildPrivateLocalImage(id, eventid, imageURLs, msgseq, apiv2, userid)
	} else if RecordURLs, ok := foundItems["local_record"]; ok && len(RecordURLs) > 0 {
		return buildPrivateLocalRecord(id, eventid, RecordURLs, msgseq, apiv2, userid)
	} else if imageURLs, ok := foundItems["url_image"]; ok && len(imageURLs) > 0 {
		return buildPrivateURLImage(id, eventid, imageURLs, msgseq, apiv2, userid)
	} else if imageURLs, ok := foundItems["url_images"]; ok && len(imageURLs) > 0 {
		return buildPrivateURLImages(id, eventid, imageURLs, msgseq, apiv2, userid)
	} else if base64URLs, ok := foundItems["base64_record"]; ok && len(base64URLs) > 0 {
		return buildPrivateBase64Record(id, eventid, base64URLs, msgseq, apiv2, userid)
	} else if recordURLs, ok := foundItems["url_record"]; ok && len(recordURLs) > 0 {
		return buildPrivateURLRecord(id, eventid, recordURLs, msgseq, apiv2, userid)
	} else if recordURLs, ok := foundItems["url_records"]; ok && len(recordURLs) > 0 {
		return buildPrivateURLRecords(id, eventid, recordURLs, msgseq, apiv2, userid)
	} else if base64Image, ok := foundItems["base64_image"]; ok && len(base64Image) > 0 {
		return buildPrivateBase64Image(id, eventid, base64Image, msgseq, apiv2, userid)
	} else if mdContent, ok := foundItems["markdown"]; ok && len(mdContent) > 0 {
		return buildPrivateMarkdown(id, eventid, mdContent, msgseq, apiv2, userid)
	} else if qqmusic, ok := foundItems["qqmusic"]; ok && len(qqmusic) > 0 {
		return buildPrivateQQMusic(id, eventid, qqmusic, msgseq)
	} else if videoURL, ok := foundItems["url_video"]; ok && len(videoURL) > 0 {
		return buildPrivateURLVideo(id, videoURL)
	} else if videoURLs, ok := foundItems["url_videos"]; ok && len(videoURLs) > 0 {
		return buildPrivateURLVideos(id, videoURLs)
	} else if base64Videos, ok := foundItems["base64_video"]; ok && len(base64Videos) > 0 {
		return buildPrivateBase64Video(id, eventid, base64Videos, msgseq, apiv2, userid)
	} else if localVideos, ok := foundItems["local_video"]; ok && len(localVideos) > 0 {
		return buildPrivateLocalVideo(id, eventid, localVideos, msgseq, apiv2, userid)
	} else if fileURLs, ok := foundItems["local_file"]; ok && len(fileURLs) > 0 {
		return buildPrivateLocalFile(id, eventid, fileURLs, foundItems, msgseq, apiv2, userid)
	} else if fileURLs, ok := foundItems["url_file"]; ok && len(fileURLs) > 0 {
		return buildPrivateURLFile(id, fileURLs, foundItems)
	} else if fileURLs, ok := foundItems["url_files"]; ok && len(fileURLs) > 0 {
		return buildPrivateURLFiles(id, fileURLs, foundItems)
	} else if base64Files, ok := foundItems["base64_file"]; ok && len(base64Files) > 0 {
		return buildPrivateBase64File(id, eventid, base64Files, msgseq, apiv2, userid)
	} else if unknownImages, ok := foundItems["unknown_image"]; ok && len(unknownImages) > 0 {
		return buildPrivateUnknownImage(id, unknownImages)
	} else if unknownRecords, ok := foundItems["unknown_record"]; ok && len(unknownRecords) > 0 {
		return buildPrivateUnknownRecord(id, unknownRecords)
	} else if unknownFiles, ok := foundItems["unknown_file"]; ok && len(unknownFiles) > 0 {
		return buildPrivateUnknownFile(id, unknownFiles, foundItems)
	} else {
		return buildPrivateText(id, eventid, messageText, msgseq)
	}
}
