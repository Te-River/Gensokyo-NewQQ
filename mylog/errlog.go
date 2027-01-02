package mylog

import (
	"encoding/json"
	"fmt"
	"log"
)

// 独立的错误日志记录函数
func ErrLogToFile(level, message string) {
	// 错误计数接线：MetricErrorCount 此前全仓零调用点，/api/status 错误计数恒为假 0（架构契约 §3.1）；
	// 无论文件日志是否启用都计数，保证错误计数反映真实错误路由量。
	IncrementErrorCount()
	if !enableFileLogGlobal {
		return
	}
	LogToFile("ERROR", fmt.Sprintf("[%s] %s", level, message))
}

// 独立的错误日志记录函数
func ErrInterfaceToFile(level, message interface{}) {
	if !enableFileLogGlobal {
		return
	}

	jsonData, err := json.Marshal(message)
	if err != nil {
		log.Printf("Error marshaling data for log: %s", err)
		return
	}

	LogToFile("ERROR", fmt.Sprintf("[%s] %s", level, string(jsonData)))
}
