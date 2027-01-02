//go:build !small

package webui

import (
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shirou/gopsutil/cpu"
	"github.com/shirou/gopsutil/disk"
	"github.com/shirou/gopsutil/host"
	"github.com/shirou/gopsutil/mem"
	"github.com/shirou/gopsutil/process"

	"github.com/hoshinonyaruko/gensokyo/mylog"
)

// StartMonitorSampler 启动监控后台采样器：启动立即首采 + 每 5 秒一采（架构契约 §4.5）。
// main 启动时调用一次（server 启动前）；单次采样 panic 不杀死采样器（迭代内恢复）。
func StartMonitorSampler() {
	go func() {
		ticker := time.NewTicker(monitorSampleInterval)
		defer ticker.Stop()
		sample := func() {
			defer mylog.RecoverPanic("webui.monitorSampler")
			appendMonitorSample(collectMonitorSample())
		}
		sample()
		for range ticker.C {
			sample()
		}
	}()
}

// collectMonitorSample 同 tick 采集一组系统/进程指标；采集失败降级为 0 值（后台 goroutine，不阻塞主链）。
func collectMonitorSample() MonitorSample {
	s := MonitorSample{T: time.Now().Unix()}
	if cpuPercent, err := cpu.Percent(time.Second, false); err == nil && len(cpuPercent) > 0 {
		s.CPU = cpuPercent[0]
	}
	if vmStat, err := mem.VirtualMemory(); err == nil && vmStat != nil {
		s.Mem = vmStat.UsedPercent
	}
	if diskStat, err := disk.Usage("/"); err == nil && diskStat != nil {
		s.Disk = diskStat.UsedPercent
	}
	if proc, err := process.NewProcess(int32(os.Getpid())); err == nil && proc != nil {
		if procPercent, err := proc.CPUPercent(); err == nil {
			s.ProcCPUPercent = procPercent
		}
		if memInfo, err := proc.MemoryInfo(); err == nil && memInfo != nil {
			s.ProcRSS = memInfo.RSS
		}
	}
	return s
}

func handleSysInfo(c *gin.Context) {
	// 获取CPU使用率
	cpuPercent, _ := cpu.Percent(time.Second, false)

	// 获取内存信息
	vmStat, _ := mem.VirtualMemory()

	// 获取磁盘使用情况
	diskStat, _ := disk.Usage("/")

	// 获取系统启动时间
	bootTime, _ := host.BootTime()

	// 获取当前进程信息
	proc, _ := process.NewProcess(int32(os.Getpid()))
	procPercent, _ := proc.CPUPercent()
	memInfo, _ := proc.MemoryInfo()
	procStartTime, _ := proc.CreateTime()

	// 构造返回的JSON数据
	sysInfo := gin.H{
		"cpu_percent": cpuPercent[0], // CPU使用率
		"memory": gin.H{
			"total":     vmStat.Total,       // 总内存
			"available": vmStat.Available,   // 可用内存
			"used":      vmStat.Total - vmStat.Available, // 已用内存
			"percent":   vmStat.UsedPercent, // 内存使用率
		},
		"disk": gin.H{
			"total":   diskStat.Total,       // 磁盘总容量
			"free":    diskStat.Free,        // 磁盘剩余空间
			"percent": diskStat.UsedPercent, // 磁盘使用率
		},
		"boot_time": bootTime, // 系统启动时间
		"process": gin.H{
			"pid":         proc.Pid,      // 当前进程ID
			"status":      "running",     // 进程状态，这里假设为运行中
			"memory_used": memInfo.RSS,   // 进程使用的内存
			"cpu_percent": procPercent,   // 进程CPU使用率
			"start_time":  procStartTime, // 进程启动时间
		},
	}
	// §4.5 附加字段：history/counters/uptime_seconds/last_message_time（既有字段形状一字不改）
	for k, v := range statusExtras() {
		sysInfo[k] = v
	}
	// 返回JSON数据
	c.JSON(http.StatusOK, sysInfo)
}
