package logger

import (
	"go.uber.org/zap/zapcore"
)

// jsonEncoderConfig 返回文件侧 JSON 编码器配置。
// 通用：保留 stack、ISO8601 时间，便于 ELK / Loki 直接索引。
//
// withCaller 为 true 时才输出 caller 字段：zap 的 caller 只有在开启
// WithCaller 后才有值，否则每行 JSON 都会多一个空字段。
func jsonEncoderConfig(withCaller bool) zapcore.EncoderConfig {
	cfg := zapcore.EncoderConfig{
		MessageKey:     "msg",
		LevelKey:       "level",
		NameKey:        "logger",
		TimeKey:        "ts",
		StacktraceKey:  "stack",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.LowercaseLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.SecondsDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}
	if withCaller {
		// 用标准的 "caller" 而不是 "_log_caller"：后者是业务字段里注入的
		// 结构化调用点（console 专用），同名会在 JSON 里产生重复键。
		cfg.CallerKey = "caller"
	}
	return cfg
}
