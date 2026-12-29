//go:build !windows
// +build !windows

package sys

// RunningByDoubleClick 检查是否通过双击直接运行
func RunningByDoubleClick() bool {
	// 非Windows平台下此功能不可用
	return false
}

// windows
func setConsoleTitleWindows(title string) error {
	// 非Windows平台下此功能不可用
	return nil
}
