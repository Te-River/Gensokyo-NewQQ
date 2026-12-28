// Package protocol 存放 Go / Rust 两侧共享的协议契约样本（testdata/*.json）。
//
// 样本是跨实现对齐的唯一真源：Go 侧由 contract_test.go 逐条断言当前实现与样本一致，
// 未来 Rust 分支直接读取同一份 JSON 做等价测试，不另抄一份期望值。
//
// 样本文件：
//   - cq_samples.json            OneBot CQ 字符串 → ParseOneBotString → SerializeString 的规范化输出
//   - action_receipt_samples.json OneBot action 回执线格式（成功 / 1400 / 1404 / 1500）
//   - config_schema_v2.json      v1→v2 键名规范化 18 组 {old,new}
//   - error_codes.json           仓库识别/处理的 QQ OpenAPI 错误码与来源注记
package protocol
