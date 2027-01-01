// 框架命令系统：bind/me/status/broadcast/link 等指令的匹配与处理
package Processor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hoshinonyaruko/gensokyo/buildinfo"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
)

func (p *Processors) HandleFrameworkCommand(messageText string, data interface{}, Type string) error {
	// 正则表达式匹配转换后的 CQ 码（包级预编译，修 M7）
	cleanedMessage := cqAtCleanRe.ReplaceAllString(messageText, "")

	// 去除字符串前后的空格
	cleanedMessage = strings.TrimSpace(cleanedMessage)
	if cleanedMessage == "t" {
		// 生成临时指令
		tempCmd := handleNoPermission()
		mylog.Printf("临时bind指令: %s 可忽略权限检查1次,或将masterid设置为空数组", tempCmd)
	}
	var err error
	var now, new, newpro1, newpro2 string
	var nowgroup, newgroup string
	var realid, realid2 string
	switch v := data.(type) {
	case *dto.WSGroupATMessageData:
		realid = v.Author.ID
	case *dto.WSGroupMessageData:
		realid = v.Author.ID
	case *dto.WSC2CMessageData:
		realid = v.Author.ID
	}

	switch v := data.(type) {
	case *dto.WSGroupATMessageData:
		realid2 = v.GroupID
	case *dto.WSGroupMessageData:
		realid2 = v.GroupID
	case *dto.WSC2CMessageData:
		realid2 = "group_private"
	}

	// 获取MasterID数组
	masterIDs := config.GetMasterID()

	// idmaps-pro获取群和用户id
	if config.GetIdmapPro() {
		newpro1, newpro2, err = idmap.RetrieveVirtualValuev2Pro(realid2, realid)
		if err != nil {
			mylog.Printf("idmaps-pro获取群和用户id 错误:%v", err)
		}
	} else {
		// 根据realid获取new(用户id)
		now, new, err = idmap.RetrieveVirtualValuev2(realid)
		if err != nil {
			mylog.Printf("根据realid获取new(用户id) 错误:%v", err)
		}
		// 根据realid获取new(群id)
		if realid2 != "group_private" {
			nowgroup, newgroup, err = idmap.RetrieveVirtualValuev2(realid2)
			if err != nil {
				mylog.Printf("根据realid获取new(群id)错误:%v", err)
			}
		} else {
			nowgroup = realid2
			newgroup = ""
		}
	}
	// 检查真实值或虚拟值是否在数组中
	var realValueIncluded, virtualValueIncluded bool

	// 如果 masterIDs 数组为空，则这两个值恒为 true
	if len(masterIDs) == 0 {
		realValueIncluded = true
		virtualValueIncluded = true
	} else {
		// 否则，检查真实值或虚拟值是否在数组中
		realValueIncluded = contains(masterIDs, realid)
		virtualValueIncluded = contains(masterIDs, new)
	}

	// me 指令处理逻辑
	if commandMatch(cleanedMessage, config.GetMePrefix()) {
		// idmaps-pro 模式下不需要检查错误，直接返回状态信息
		if config.GetIdmapPro() {
			// 构造清晰的对应关系信息
			userMapping := fmt.Sprintf("当前真实值（用户）/当前虚拟值（用户） = [%s/%s]", realid, newpro2)
			groupMapping := fmt.Sprintf("当前真实值（群/频道）/当前虚拟值（群/频道） = [%s/%s]", realid2, newpro1)

			// 构造 bind 指令的使用说明
			bindInstruction := fmt.Sprintf("bind 指令: %s 当前虚拟值(用户) 目标虚拟值(用户) [当前虚拟值(群/频道) 目标虚拟值(群/频道)]", config.GetBindPrefix())

			// 发送整合后的消息
			message := fmt.Sprintf("idmaps-pro状态:\n%s\n%s\n%s", userMapping, groupMapping, bindInstruction)
			SendMessage(message, data, Type, p.Api, p.Apiv2)
		} else {
			if Type == "group_private" {
				SendMessage("目前状态:\n当前真实值(用户) "+now+"\n当前虚拟值(用户) "+new+"\nbind指令:"+config.GetBindPrefix()+" 当前虚拟值"+" 目标虚拟值", data, Type, p.Api, p.Apiv2)
			} else {
				SendMessage("目前状态:\n当前真实值(用户) "+now+"\n当前虚拟值(用户) "+new+"\n当前真实值(群/频道) "+nowgroup+"\n当前虚拟值(群/频道) "+newgroup+"\nbind指令:"+config.GetBindPrefix()+" 当前虚拟值"+" 目标虚拟值", data, Type, p.Api, p.Apiv2)
			}
		}
		return nil
	}

	fields := strings.Fields(cleanedMessage)

	// 首先确保消息不是空的，然后检查是否是有效的临时指令
	if len(fields) > 0 && isValidTemporaryCommand(fields[0]) {
		// 执行 bind 操作
		if config.GetIdmapPro() {
			err := performBindOperationV2(cleanedMessage, data, Type, p.Api, p.Apiv2, newpro1)
			if err != nil {
				mylog.Printf("bind遇到错误:%v", err)
			}
		} else {
			err := performBindOperation(cleanedMessage, data, Type, p.Api, p.Apiv2)
			if err != nil {
				mylog.Printf("bind遇到错误:%v", err)
			}
		}
		return nil
	}

	// 如果不是临时指令，检查是否具有执行bind操作的权限并且消息以特定前缀开始
	bindMatched := commandMatch(cleanedMessage, config.GetBindPrefix())
	if (realValueIncluded || virtualValueIncluded) && bindMatched {
		// 执行 bind 操作
		if config.GetIdmapPro() {
			err := performBindOperationV2(cleanedMessage, data, Type, p.Api, p.Apiv2, newpro1)
			if err != nil {
				mylog.Printf("bind遇到错误:%v", err)
			}
		} else {
			err := performBindOperation(cleanedMessage, data, Type, p.Api, p.Apiv2)
			if err != nil {
				mylog.Printf("bind遇到错误:%v", err)
			}
		}
		return nil
	} else if bindMatched {
		// 生成临时指令
		tempCmd := handleNoPermission()
		mylog.Printf("您没有权限,使用临时指令：%s 忽略权限检查,或将masterid设置为空数组", tempCmd)
		return SendMessage("您没有权限,请配置config.yml或查看日志,使用临时指令", data, Type, p.Api, p.Apiv2)
	}

	// status 指令
	if commandMatch(cleanedMessage, config.GetStatusPrefix()) {
		return SendMessage(buildStatusText(), data, Type, p.Api, p.Apiv2)
	}

	// broadcast 指令
	broadcastMatched := commandMatch(cleanedMessage, config.GetBroadcastPrefix())
	if broadcastMatched && !(realValueIncluded || virtualValueIncluded) {
		return SendMessage("您没有权限执行广播指令，请在 config.yml 的 master_id 中配置当前用户。", data, Type, p.Api, p.Apiv2)
	}
	if broadcastMatched {
		broadcastPrefix := strings.TrimSpace(config.GetBroadcastPrefix())
		broadcastMsg := strings.TrimSpace(strings.TrimPrefix(cleanedMessage, broadcastPrefix))
		if broadcastMsg == "" {
			return SendMessage("广播内容不能为空。用法: "+broadcastPrefix+" <内容>", data, Type, p.Api, p.Apiv2)
		}

		// 获取常规群组 ID
		groupIDs, err := idmap.FindKeysBySubAndType("group", "type")
		if err != nil {
			mylog.Printf("Broadcast: find keys in idmap failed: %v", err)
		}

		// 异步并发广播到群聊
		for _, grpID := range groupIDs {
			go func(gID string) {
				defer mylog.RecoverPanic("processor.groupBroadcast")
				_, _ = p.Apiv2.PostGroupMessage(context.TODO(), gID, &dto.MessageToCreate{
					Content: broadcastMsg,
					MsgType: 0,
				})
			}(grpID)
		}

		return SendMessage(fmt.Sprintf("已向 %d 个群聊提交广播请求。", len(groupIDs)), data, Type, p.Api, p.Apiv2)
	}

	//link指令
	if commandMatch(cleanedMessage, config.GetLinkPrefix()) {
		md, kb := generateMdByConfig()
		SendMessageMd(md, kb, data, Type, p.Api, p.Apiv2)
	}

	return nil
}

func commandDisabled(prefix string) bool {
	trimmed := strings.TrimSpace(prefix)
	return trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "/disabled")
}

func commandMatch(message, prefix string) bool {
	if commandDisabled(prefix) {
		return false
	}
	return strings.HasPrefix(message, strings.TrimSpace(prefix))
}

func buildStatusText() string {
	msgRecv := atomic.LoadUint64(&mylog.MetricMsgReceived)
	msgSent := atomic.LoadUint64(&mylog.MetricMsgSent)
	errCount := atomic.LoadUint64(&mylog.MetricErrorCount)
	slowEvents := atomic.LoadUint64(&mylog.MetricSlowEvents)

	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	memAllocMB := m.Alloc / 1024 / 1024

	return fmt.Sprintf(
		"Gensokyo Status\n"+
			"  - Version: %s\n"+
			"  - Recv/Send: %d / %d\n"+
			"  - Slow/Error: %d / %d\n"+
			"  - Mem: %d MB with %d goroutines\n"+
			"  - Uptime: %s",
		buildinfo.Version(),
		msgRecv, msgSent,
		slowEvents, errCount,
		memAllocMB, runtime.NumGoroutine(),
		formatUptime(time.Since(mylog.StartTime)),
	)
}

func formatUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}

	totalSeconds := int64(d / time.Second)
	years := totalSeconds / (365 * 24 * 3600)
	totalSeconds %= 365 * 24 * 3600
	months := totalSeconds / (30 * 24 * 3600)
	totalSeconds %= 30 * 24 * 3600
	days := totalSeconds / (24 * 3600)
	totalSeconds %= 24 * 3600
	hours := totalSeconds / 3600
	totalSeconds %= 3600
	minutes := totalSeconds / 60
	seconds := d.Seconds() - float64(int64(d/time.Minute)*60)

	parts := make([]string, 0, 6)
	if years > 0 {
		parts = append(parts, fmt.Sprintf("%dy", years))
	}
	if len(parts) > 0 || months > 0 {
		parts = append(parts, fmt.Sprintf("%dm", months))
	}
	if len(parts) > 0 || days > 0 {
		parts = append(parts, fmt.Sprintf("%dd", days))
	}
	if len(parts) > 0 || hours > 0 {
		parts = append(parts, fmt.Sprintf("%dh", hours))
	}
	if len(parts) > 0 || minutes > 0 {
		parts = append(parts, fmt.Sprintf("%dm", minutes))
	}
	parts = append(parts, fmt.Sprintf("%.2f", seconds))
	return strings.Join(parts, " ")
}

// 生成由两个英文字母构成的唯一临时指令
func generateTemporaryCommand() (string, error) {
	bytes := make([]byte, 1) // 生成1字节的随机数，足以表示2个十六进制字符
	if _, err := rand.Read(bytes); err != nil {
		return "", err // 处理随机数生成错误
	}
	command := hex.EncodeToString(bytes)[:2] // 将1字节转换为2个十六进制字符
	return command, nil
}

// 生成并添加一个新的临时指令
func handleNoPermission() string {
	idmap.MutexT.Lock()
	defer idmap.MutexT.Unlock()

	cmd, _ := generateTemporaryCommand()
	idmap.TemporaryCommands = append(idmap.TemporaryCommands, cmd)
	return cmd
}

// 检查指令是否是有效的临时指令
func isValidTemporaryCommand(cmd string) bool {
	idmap.MutexT.Lock()
	defer idmap.MutexT.Unlock()

	for i, tempCmd := range idmap.TemporaryCommands {
		if tempCmd == cmd {
			// 删除已验证的临时指令
			idmap.TemporaryCommands = append(idmap.TemporaryCommands[:i], idmap.TemporaryCommands[i+1:]...)
			return true
		}
	}
	return false
}
