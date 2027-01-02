package config

import (
	"fmt"
	"strings"
	"sync"
)

// 获取 PutInteractionDelay 延迟
func GetPutInteractionDelay() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get PutInteractionDelay.")
		return 0
	}
	return instance.Settings.PutInteractionDelay
}

// 获取Fix11300开关
func GetFix11300() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to Fix11300 value.")
		return false
	}
	return instance.Settings.Fix11300
}

// 获取 GetGlobalInteractionToMessage 的值
func GetGlobalInteractionToMessage() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GlobalInteractionToMessage value.")
		return false
	}
	return instance.Settings.GlobalInteractionToMessage
}

// 获取 AutoPutInteraction 的值
func GetAutoPutInteraction() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to AutoPutInteraction value.")
		return false
	}
	return instance.Settings.AutoPutInteraction
}

// 获取 GetGroupListDelay  数量
func GetGroupListDelay() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get GetGroupListDelay.")
		return 0
	}
	return instance.Settings.GetGroupListDelay
}

// 获取DefaultChangeWord
func GetDefaultChangeWord() string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.DefaultChangeWord
	}
	return "*"
}

// 获取敏感词替换状态
func GetEnableChangeWord() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to EnableChangeWord.")
		return false
	}
	return instance.Settings.EnableChangeWord
}

// 获取 AutoWithdraw 数组
func GetAutoWithdraw() []string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get AutoWithdraw.")
		return nil
	}
	return instance.Settings.AutoWithdraw
}

// 获取 GetAutoWithdrawTime  数量
func GetAutoWithdrawTime() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get AutoWithdrawTime.")
		return 0
	}
	return instance.Settings.AutoWithdrawTime
}

// 获取 GetBotForumTitle
func GetBotForumTitle() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get BotForumTitle.")
		return ""
	}
	return instance.Settings.BotForumTitle
}

// 获取 TransFormApiIds 的值
func GetTransFormApiIds() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to TransFormApiIds value.")
		return false
	}
	return instance.Settings.TransFormApiIds
}

// 获取 CustomTemplateID 的值
func GetCustomTemplateID() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get CustomTemplateID.")
		return ""
	}
	return instance.Settings.CustomTemplateID
}

// 获取Alias的值
func GetAlias() []string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.Alias
	}
	return nil // 返回nil，如果instance为nil
}

// 获取SelfIntroduce的值
func GetSelfIntroduce() []string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.SelfIntroduce
	}
	return nil // 返回nil，如果instance为nil
}

// 获取 KeyBoardIDD 的值
func GetKeyBoardID() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get KeyBoardID.")
		return ""
	}
	return instance.Settings.KeyBoardID
}

// 获取Enters的值
func GetEnters() []string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.Enters
	}
	return nil // 返回nil，如果instance为nil
}

// 获取EntersExcept
func GetEntersExcept() []string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.EntersExcept
	}
	return nil // 返回nil，如果instance为nil
}

// 获取Uin int64
func GetUinint64() int64 {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.Uin
	}
	return 0
}

// 获取Uin String
func GetUinStr() string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return fmt.Sprintf("%d", instance.Settings.Uin)
	}
	return "0"
}

// 获取GlobalGroupMsgRejectReciveEventToMessage状态
func GetGlobalGroupMsgRejectReciveEventToMessage() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GlobalGroupMsgRejectReciveEventToMessage.")
		return false
	}
	return instance.Settings.GlobalGroupMsgRejectReciveEventToMessage
}

// 获取 PutInteractionExcept 数组
func GetPutInteractionExcept() []string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get PutInteractionExcept.")
		return nil
	}
	return instance.Settings.PutInteractionExcept
}

// 获取ThreadsRetMsg的值
func GetThreadsRetMsg() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to ThreadsRetMsg value.")
		return false
	}
	return instance.Settings.ThreadsRetMsg
}

// 获取CQParseMode的值（CQ 码解析器模式）
// 取值 legacy|shadow|new；空值/非法值一律回退 legacy（合并后零行为变化，用户显式 opt-in）
func GetCQParseMode() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		return "legacy"
	}
	switch instance.Settings.CQParseMode {
	case "shadow", "new":
		return instance.Settings.CQParseMode
	default:
		if instance.Settings.CQParseMode != "" {
			// 修 Minor：首次命中非法值（含大小写错写）输出警告，值仍回退 legacy
			cqParseModeWarnOnce.Do(func() {
				fmt.Println("Warning: 配置项 cq_parse_mode=\"" + instance.Settings.CQParseMode + "\" 非法（大小写敏感，可选 legacy|shadow|new），已回退 legacy")
			})
		}
		return "legacy"
	}
}

func GetStringAction() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to StringAction value.")
		return false
	}
	return instance.Settings.StringAction
}

// 获取NoRetMsg的值
func GetNoRetMsg() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to NoRetMsg value.")
		return false
	}
	return instance.Settings.NoRetMsg
}

// GetGlobalC2CMsgRejectMessage 获取C2C拒绝时的自定义文本
func GetGlobalC2CMsgRejectMessage() string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.GlobalC2CMsgRejectMessage
	}
	return ""
}

// GetGlobalC2CMsgReceiveMessage 获取C2C开启时的自定义文本
func GetGlobalC2CMsgReceiveMessage() string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.GlobalC2CMsgReceiveMessage
	}
	return ""
}

func GetUnionID() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to UnionID value.")
		return false
	}
	return instance.Settings.UnionID
}

// GetGlobalC2CMsgSwitchEventToMessage 获取是否将C2C开关事件转换为消息
func GetGlobalC2CMsgSwitchEventToMessage() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetGlobalC2CMsgSwitchEventToMessage.")
		return false
	}
	return instance.Settings.GlobalC2CMsgSwitchEventToMessage
}

// cqParseModeWarnOnce 非法 cq_parse_mode 警告只输出一次，防热重载/高频调用刷屏。
// 注意：config 不能 import mylog（mylog 反向依赖 config 会成环），按本文件
// 既有惯例以 fmt.Println 输出。
var cqParseModeWarnOnce sync.Once

// 获取EntersAsBlock状态
func GetEntersAsBlock() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to EntersAsBlock.")
		return false
	}
	return instance.Settings.EntersAsBlock
}

// 获取NativeMD状态
func GetNativeMD() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to NativeMD.")
		return false
	}
	return instance.Settings.NativeMD
}

// 获取GlobalGroupMsgRejectMessage
func GetGlobalGroupMsgRejectMessage() string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.GlobalGroupMsgRejectMessage
	}
	return ""
}

// 获取GlobalGroupMsgRejectMessage
func GetGlobalGroupMsgReceiveMessage() string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.GlobalGroupMsgReceiveMessage
	}
	return ""
}

// 获取DowntimeMessage
func GetDowntimeMessage() string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.DowntimeMessage
	}
	return ""
}

// 获取DisableErrorChan的值
func GetDisableErrorChan() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to DisableErrorChan value.")
		return false
	}
	return instance.Settings.DisableErrorChan
}

// 获取StringOb11的值
func GetStringOb11() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to StringOb11 value.")
		return false
	}
	return instance.Settings.StringOb11
}

// 获取GetDoNotReplaceAppid的值
func GetDoNotReplaceAppid() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to DoNotReplaceAppid value.")
		return false
	}
	return instance.Settings.DoNotReplaceAppid
}

// 获取GetMemoryMsgid的值
func GetMemoryMsgid() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to MemoryMsgid value.")
		return false
	}
	return instance.Settings.MemoryMsgid
}

func GetSuppressDisallowedIntents() bool {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return false
	}
	return instance.Settings.SuppressDisallowedIntents
}

// GetImageLimit 返回 ImageLimit 的值
func GetImageLimit() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get image limit value.")
		return 0 // 或者返回一个默认的 ImageLimit 值
	}

	return instance.Settings.ImageLimit
}

// 获取GetDevMsgID的值
func GetDevMsgID() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetDevMsgID value.")
		return false
	}
	return instance.Settings.DevMessgeID
}

// 获取AppID String
func GetAppIDStr() string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return fmt.Sprintf("%d", instance.Settings.AppID)
	}
	return "0"
}

// 获取MasterID数组
func GetMasterID() []string {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.MasterID
	}
	return nil // 返回nil，如果instance为nil
}

// 获取GetRemoveBotAtGroup的值
func GetRemoveBotAtGroup() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetRemoveBotAtGroup value.")
		return false
	}
	return instance.Settings.RemoveBotAtGroup
}

// GetRecordBitRate 返回 RecordBitRate
func GetRecordBitRate() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetRecordBitRate value.")
		return 0 // 或者返回一个默认的 ImageLimit 值
	}

	return instance.Settings.RecordBitRate
}

// 获取GetSendError的值
func GetSendError() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetSendError value.")
		return true
	}
	return instance.Settings.SendError
}

// 获取ImageLimitB的值
func GetImageLimitB() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to ImageLimitB value.")
		return 100
	}
	return instance.Settings.ImageLimitB
}

// GetRecordSampleRate 返回 RecordSampleRate的值
func GetRecordSampleRate() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetRecordSampleRate value.")
		return 0 // 或者返回一个默认的 ImageLimit 值
	}

	return instance.Settings.RecordSampleRate
}

// 获取AppID
func GetAppID() uint64 {
	mu.RLock()
	defer mu.RUnlock()
	if instance != nil {
		return instance.Settings.AppID
	}
	return 0 // or whatever default value you'd like to return if instance is nil
}

// 获取Develop_Acdir服务的地址
func GetDevelop_Acdir() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get DevlopAcDir.")
		return ""
	}
	return instance.Settings.DevlopAcDir
}

// 获取双向ehco
func GetTwoWayEcho() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get lotus value.")
		return false
	}
	return instance.Settings.TwoWayEcho
}

// 获取DevBotid
func GetDevBotid() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get DevBotid.")
		return "1234"
	}
	return instance.Settings.DevBotid
}

// 获取GetForwardMsgLimit
func GetForwardMsgLimit() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get GetForwardMsgLimit.")
		return 3
	}
	return instance.Settings.ForwardMsgLimit
}

// 获取LazyMessageId状态
func GetLazyMessageId() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get LazyMessageId value.")
		return false
	}
	return instance.Settings.LazyMessageId
}

// 获取ConvertOtherAt的值
func GetConvertOtherAt() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get ConvertOtherAt value.")
		return false
	}
	return instance.Settings.ConvertOtherAt
}

// 获取Array的值
func GetArrayValue() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get array value.")
		return false
	}
	return instance.Settings.Array
}

// 获取HashID
func GetHashIDValue() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get hashid value.")
		return false
	}
	return instance.Settings.HashID
}

// 获取RemoveAt的值
func GetRemoveAt() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to get RemoveAt value.")
		return false
	}
	return instance.Settings.RemoveAt
}

// 获取GetSaveError的值
func GetSaveError() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetSaveError value.")
		return true
	}
	return instance.Settings.SaveError
}

// 获取GetRamDomSeq的值
func GetRamDomSeq() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetRamDomSeq value.")
		return false
	}
	return instance.Settings.RamDomSeq
}

// 获取GetUrlToQrimage的值
func GetUrlToQrimage() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetUrlToQrimage value.")
		return false
	}
	return instance.Settings.UrlToQrimage
}

// 获取GetTransferUrl的值
func GetTransferUrl() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetTransferUrl value.")
		return false
	}
	return instance.Settings.TransferUrl
}

// 获取GetTransferUrl的值
func GetNativeOb11() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to NativeOb11 value.")
		return false
	}
	return instance.Settings.NativeOb11
}

func GetUseUin() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to UseUin value.")
		return false
	}
	return instance.Settings.UseUin
}

// 获取GetQrSize的值
func GetQrSize() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to QrSize value.")
		return 200
	}
	return instance.Settings.QrSize
}

// GetDiscoverUnknownEvents 获取是否订阅所有未知 intent 位
func GetDiscoverUnknownEvents() bool {
	mu.RLock()
	defer mu.RUnlock()
	if instance == nil {
		return false
	}
	return instance.Settings.DiscoverUnknownEvents
}

func GetIdmapIsolation() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to IdmapIsolation value.")
		return false
	}
	return instance.Settings.IdmapIsolation
}

func GetIdmapLegacyCompat() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to IdmapLegacyCompat value.")
		return false
	}
	return instance.Settings.IdmapLegacyCompat
}

// 获取GetAtoPCount的值
func GetAtoPCount() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to AtoPCount value.")
		return 5
	}
	return instance.Settings.AtoPCount
}

// GetIdmapPro 已废弃。MultiMap idmap 始终启用，旧 idmap_pro 分支保持关闭。
func GetIdmapPro() bool {
	return false
}

func GetOpUserIDType() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to OpUserIDType value.")
		return "vuin"
	}
	value := strings.ToLower(strings.TrimSpace(instance.Settings.OpUserIDType))
	switch value {
	case "raw", "ruin", "vuin":
		return value
	default:
		return "vuin"
	}
}

// 获取GetAddAtGroup的值
func GetAddAtGroup() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetAddGroupAt value.")
		return true
	}
	return instance.Settings.AddAtGroup
}

// 获取GetUrlPicTransfer的值
func GetUrlPicTransfer() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetUrlPicTransfer value.")
		return true
	}
	return instance.Settings.UrlPicTransfer
}

func GetMsgIDTTLSeconds() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to MsgIDTTLSeconds value.")
		return 3600
	}
	if instance.Settings.MsgIDTTLSeconds <= 0 {
		return 3600
	}
	return instance.Settings.MsgIDTTLSeconds
}

// 获取GetCustomBotName的值
func GetCustomBotName() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetCustomBotName value.")
		return "Gensokyo全域机器人"
	}
	return instance.Settings.CustomBotName
}

// 获取send_delay的值
func GetSendDelay() int {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetSendDelay value.")
		return 300
	}
	return instance.Settings.SendDelay
}

// 获取GetCardAndNick的值
func GetCardAndNick() string {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetCardAndNick value.")
		return ""
	}
	return instance.Settings.CardAndNick
}

// 获取GetAutoBind的值
func GetAutoBind() bool {
	mu.RLock()
	defer mu.RUnlock()

	if instance == nil {
		fmt.Println("Warning: instance is nil when trying to GetAutoBind value.")
		return false
	}
	return instance.Settings.AutoBind
}
