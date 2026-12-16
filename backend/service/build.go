package service

// 发布流水线通过 -X rabbit-panel/service.UpdateManifestPublicKey=... 写入公钥。
// 保留原链接符号，避免拆包后旧构建命令静默丢失签名校验配置。
var UpdateManifestPublicKey = ""
