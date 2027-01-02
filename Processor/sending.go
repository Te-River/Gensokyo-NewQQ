// 对外广播与消息发送：WS 客户端广播、反向 HTTP 上报与 SendMessage 家族
package Processor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/go-multierror"
	"github.com/hoshinonyaruko/gensokyo/callapi"
	"github.com/hoshinonyaruko/gensokyo/config"
	"github.com/hoshinonyaruko/gensokyo/echo"
	"github.com/hoshinonyaruko/gensokyo/handlers"
	"github.com/hoshinonyaruko/gensokyo/idmap"
	"github.com/hoshinonyaruko/gensokyo/mylog"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/dto/keyboard"
	"github.com/tencent-connect/botgo/openapi"
)

// 发信息给所有连接正向ws的客户端
func (p *Processors) SendMessageToAllClients(message map[string]interface{}) error {
	applyOpUserIDType(message)
	var result *multierror.Error

	for _, client := range p.WsServerClientsSnapshot() {
		// 使用接口的方法
		err := client.SendMessage(message)
		if err != nil {
			// Append the error to our result
			result = multierror.Append(result, fmt.Errorf("failed to send to client: %w", err))
		}
	}

	// This will return nil if no errors were added
	return result.ErrorOrNil()
}

// 方便快捷的发信息函数
func (p *Processors) BroadcastMessageToAllFAF(message map[string]interface{}, api openapi.MessageAPI, data interface{}) error {
	applyOpUserIDType(message)
	// 并发发送到我们作为客户端的Wsclient
	for _, client := range p.WsClientsSnapshot() {
		go func(c callapi.WebSocketServerClienter) {
			defer mylog.RecoverPanic("processor.broadcast")
			_ = c.SendMessage(message) // 忽略错误
		}(client)
	}

	// 并发发送到我们作为服务器连接到我们的WsServerClients
	for _, serverClient := range p.WsServerClientsSnapshot() {
		go func(sc callapi.WebSocketServerClienter) {
			defer mylog.RecoverPanic("processor.broadcast")
			_ = sc.SendMessage(message) // 忽略错误
		}(serverClient)
	}

	// 不再等待所有 goroutine 完成，直接返回
	return nil
}

// 方便快捷的发信息函数
func (p *Processors) BroadcastMessageToAll(message map[string]interface{}, api openapi.MessageAPI, data interface{}) error {
	applyOpUserIDType(message)
	var wg sync.WaitGroup
	// 取一次快照：迭代与末尾全失败判定共用同一份计数，避免中途增删导致口径漂移
	wsClients := p.WsClientsSnapshot()
	serverClients := p.WsServerClientsSnapshot()
	errorCh := make(chan string, len(wsClients)+len(serverClients))
	defer close(errorCh)

	// 并发发送到我们作为客户端的Wsclient
	for _, client := range wsClients {
		wg.Add(1)
		go func(c callapi.WebSocketServerClienter) {
			defer wg.Done()
			defer mylog.RecoverPanic("processor.broadcastWait")
			if err := c.SendMessage(message); err != nil {
				errorCh <- fmt.Sprintf("error sending message via wsclient: %v", err)
			}
		}(client)
	}

	// 并发发送到我们作为服务器连接到我们的WsServerClients
	for _, serverClient := range serverClients {
		wg.Add(1)
		go func(sc callapi.WebSocketServerClienter) {
			defer wg.Done()
			defer mylog.RecoverPanic("processor.broadcastWait")
			if err := sc.SendMessage(message); err != nil {
				errorCh <- fmt.Sprintf("error sending message via WsServerClient: %v", err)
			}
		}(serverClient)
	}

	wg.Wait() // 等待所有goroutine完成

	var errors []string
	failed := 0
	for len(errorCh) > 0 {
		err := <-errorCh
		errors = append(errors, err)
		failed++
	}

	// 仅对连接正反ws的bot应用这个判断
	if !p.Settings.HttpOnlyBot {
		// 检查是否所有尝试都失败了
		if failed == len(wsClients)+len(serverClients) {
			// 处理全部失败的情况
			fmt.Println("All ws event sending attempts failed.")
			downtimemessgae := config.GetDowntimeMessage()
			switch v := data.(type) {
			case *dto.WSGroupATMessageData:
				msgtocreate := &dto.MessageToCreate{
					Content: downtimemessgae,
					MsgID:   v.ID,
					MsgSeq:  1,
					MsgType: 0, // 默认文本类型
				}
				api.PostGroupMessage(context.Background(), v.GroupID, msgtocreate)
			case *dto.WSC2CMessageData:
				msgtocreate := &dto.MessageToCreate{
					Content: downtimemessgae,
					MsgID:   v.ID,
					MsgSeq:  1,
					MsgType: 0, // 默认文本类型
				}
				api.PostC2CMessage(context.Background(), v.Author.ID, msgtocreate)
			}
		}
	}

	// 判断是否填写了反向post地址
	if !allEmpty(config.GetPostUrl()) {
		go PostMessageToUrls(message)
	}

	if len(errors) > 0 {
		return fmt.Errorf("%s", strings.Join(errors, "; "))
	}

	return nil
}

// allEmpty checks if all the strings in the slice are empty.
func allEmpty(addresses []string) bool {
	for _, addr := range addresses {
		if addr != "" {
			return false
		}
	}
	return true
}

// PostMessageToUrls 使用并发 goroutines 上报信息给多个反向 HTTP URL
func PostMessageToUrls(message map[string]interface{}) {
	// 获取上报 URL 列表
	postUrls := config.GetPostUrl()

	// 检查 postUrls 是否为空
	if len(postUrls) == 0 {
		return
	}

	// 转换 message 为 JSON 字符串
	jsonString, err := handlers.ConvertMapToJSONString(message)
	if err != nil {
		mylog.Printf("Error converting message to JSON: %v", err)
		return
	}

	// 使用 WaitGroup 等待所有 goroutines 完成
	var wg sync.WaitGroup
	for _, url := range postUrls {
		wg.Add(1)
		// 启动一个 goroutine
		go func(url string) {
			defer wg.Done() // 确保减少 WaitGroup 的计数器
			defer mylog.RecoverPanic("processor.postUrl")
			sendPostRequest(jsonString, url)
		}(url)
	}
	wg.Wait() // 等待所有 goroutine 完成
}

// sendPostRequest 发送单个 POST 请求
func sendPostRequest(jsonString, url string) {
	// 创建请求体
	reqBody := bytes.NewBufferString(jsonString)

	// 创建 POST 请求
	req, err := http.NewRequest("POST", url, reqBody)
	if err != nil {
		mylog.Printf("Error creating POST request to %s: %v", url, err)
		return
	}

	// 设置请求头
	req.Header.Set("Content-Type", "application/json")
	// 设置 X-Self-ID
	var selfid string
	if config.GetUseUin() {
		selfid = config.GetUinStr()
	} else {
		selfid = config.GetAppIDStr()
	}
	req.Header.Set("X-Self-ID", selfid)

	// 发送请求
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		mylog.Printf("Error sending POST request to %s: %v", url, err)
		return
	}
	defer resp.Body.Close() // 确保释放网络资源

	// 可以在此处添加更多的响应处理逻辑
	mylog.Printf("Posted to %s successfully", url)
}

// SendMessage 发送消息根据不同的类型
func SendMessage(messageText string, data interface{}, messageType string, api openapi.OpenAPI, apiv2 openapi.OpenAPI) error {
	// 强制类型转换，获取Message结构
	var msg *dto.Message
	switch v := data.(type) {
	case *dto.WSGroupATMessageData:
		msg = (*dto.Message)(v)
	case *dto.WSGroupMessageData:
		msg = (*dto.Message)(v)
		msg = (*dto.Message)(v)
	default:
		return fmt.Errorf("不支持的消息事件类型 %T", data)
	}
	switch messageType {
	case "group":
		// 处理群组消息
		msgseq := echo.NextMappingSeq(msg.ID)
		textMsg, _ := handlers.GenerateReplyMessage(msg.ID, nil, messageText, msgseq, nil)
		response, err := apiv2.PostGroupMessage(context.TODO(), msg.GroupID, textMsg)
		if err != nil {
			mylog.Printf("发送文本群组信息失败: %v", err)
			return err
		}
		if response != nil && response.Message != nil {
			idmap.StoreLatestBotMsgID(msg.GroupID, response.Message.ID)
		}

	case "group_private":
		// 处理群组私聊消息
		msgseq := echo.NextMappingSeq(msg.ID)
		textMsg, _ := handlers.GenerateReplyMessage(msg.ID, nil, messageText, msgseq, nil)
		_, err := apiv2.PostC2CMessage(context.TODO(), msg.Author.ID, textMsg)
		if err != nil {
			mylog.Printf("发送文本私聊信息失败: %v", err)
			return err
		}

	default:
		return errors.New("未知的消息类型")
	}

	return nil
}

// SendMessageMd  发送Md消息根据不同的类型
func SendMessageMd(md *dto.Markdown, kb *keyboard.MessageKeyboard, data interface{}, messageType string, api openapi.OpenAPI, apiv2 openapi.OpenAPI) error {
	// 强制类型转换，获取Message结构
	var msg *dto.Message
	switch v := data.(type) {
	case *dto.WSGroupATMessageData:
		msg = (*dto.Message)(v)
		msg = (*dto.Message)(v)
	case *dto.WSC2CMessageData:
		msg = (*dto.Message)(v)
	default:
		return fmt.Errorf("不支持的消息事件类型 %T", data)
	}
	switch messageType {
	case "group":
		// 处理群组消息
		msgseq := echo.CurrentAndIncrementMappingSeq(msg.ID)
		Message := &dto.MessageToCreate{
			Content:  "markdown",
			MsgID:    msg.ID,
			MsgSeq:   msgseq,
			Markdown: md,
			Keyboard: kb,
			MsgType:  2, //md信息
		}
		Message.Timestamp = time.Now().Unix() // 设置时间戳
		response, err := apiv2.PostGroupMessage(context.TODO(), msg.GroupID, Message)
		if err != nil {
			mylog.Printf("发送文本群组信息失败: %v", err)
			return err
		}
		if response != nil && response.Message != nil {
			idmap.StoreLatestBotMsgID(msg.GroupID, response.Message.ID)
		}

	case "group_private":
		// 处理群组私聊消息
		msgseq := echo.CurrentAndIncrementMappingSeq(msg.ID)
		Message := &dto.MessageToCreate{
			Content:  "markdown",
			MsgID:    msg.ID,
			MsgSeq:   msgseq,
			Markdown: md,
			Keyboard: kb,
			MsgType:  2, //md信息
		}
		Message.Timestamp = time.Now().Unix() // 设置时间戳
		_, err := apiv2.PostC2CMessage(context.TODO(), msg.Author.ID, Message)
		if err != nil {
			mylog.Printf("发送文本私聊信息失败: %v", err)
			return err
		}

	default:
		return errors.New("未知的消息类型")
	}

	return nil
}

// SendMessageMdAddBot  发送Md消息在AddBot事件
func SendMessageMdAddBot(md *dto.Markdown, kb *keyboard.MessageKeyboard, data *dto.GroupAddBotEvent, api openapi.OpenAPI, apiv2 openapi.OpenAPI) error {

	// 处理群组消息
	msgseq := echo.CurrentAndIncrementMappingSeq(data.EventID)
	Message := &dto.MessageToCreate{
		Content:  "markdown",
		EventID:  data.EventID,
		MsgSeq:   msgseq,
		Markdown: md,
		Keyboard: kb,
		MsgType:  2, //md信息
	}

	Message.Timestamp = time.Now().Unix() // 设置时间戳
	_, err := apiv2.PostGroupMessage(context.TODO(), data.GroupOpenID, Message)
	if err != nil {
		mylog.Printf("发送文本群组信息失败: %v", err)
		return err
	}

	return nil
}
