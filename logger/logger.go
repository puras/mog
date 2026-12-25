package logger

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sync/atomic"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// callerFieldKey 是 Logger.Info/Warn/Error 自动注入的 field key，
// 业务层无需关心，console encoder / JSON encoder 都会识别。
const callerFieldKey = "_log_caller"

// callerFieldValue 携带现场 caller 信息（file:line）。
// 用 zapcore.ObjectMarshaler 让序列化可控。
type callerFieldValue struct {
	file string
	line int
}

func (c callerFieldValue) String() string {
	if c.file == "" {
		return ""
	}
	return fmt.Sprintf("%s:%d", c.file, c.line)
}

// MarshalLogObject 让 JSON encoder 直接拿到 file/line 两个字段。
func (c callerFieldValue) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("file", c.file)
	enc.AddInt("line", c.line)
	return nil
}

// loggerPkgDir 是本包所在目录，用于识别栈帧是否属于 logger 包自身。
// 不能用路径子串 "/logger/" 判断：业务包（如 internal/logger/）会被误伤。
var loggerPkgDir = func() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return ""
	}
	return filepath.Dir(file)
}()

// maxCallerScan 是向上探测栈帧的最大层数。
const maxCallerScan = 16

// inLoggerPkg 判断栈帧文件是否位于 logger 包目录内。
func inLoggerPkg(file string) bool {
	if loggerPkgDir == "" || file == "" {
		return false
	}
	return filepath.Dir(file) == loggerPkgDir
}

// addCallerField 用 runtime.Caller 抓 caller，封装成 zap.Field。
// 从给定的 baseSkip 出发向上探测，跳过 logger 包自身的帧，
// 找到第一个业务调用方。这样无论 Logger.Info 上层包了几层都能准确定位。
func addCallerField(baseSkip int) zapcore.Field {
	for skip := baseSkip; skip < baseSkip+maxCallerScan; skip++ {
		_, file, line, ok := runtime.Caller(skip)
		if !ok {
			return zap.Skip()
		}
		// 跳过自身：caller file 在 logger 包内就不是业务。
		if inLoggerPkg(file) {
			continue
		}
		return zap.Object(callerFieldKey, callerFieldValue{file: file, line: line})
	}
	return zap.Skip()
}

// extractCaller 从 fields 中拿出 callerField（如果有）。
func extractCaller(fields []zapcore.Field) (zapcore.Field, bool) {
	for _, f := range fields {
		if f.Key == callerFieldKey {
			return f, true
		}
	}
	return zapcore.Field{}, false
}

// 内部全局 zap logger 句柄，由 Init() 一次性安装。
var globalLogger atomic.Pointer[zap.Logger]

// SetGlobal 仅在测试或 fallback 场景使用。业务应调用 Init。
// 传 nil 表示清空全局 logger：此前是空操作，测试里的「还原」根本还原不掉。
func SetGlobal(l *zap.Logger) {
	if l == nil {
		globalLogger.Store(nil)
		zap.ReplaceGlobals(zap.NewNop())
		return
	}
	globalLogger.Store(l)
	zap.ReplaceGlobals(l)
}

// L 返回底层 zap logger，可能为 nil。
func L() *zap.Logger {
	return globalLogger.Load()
}

// From 返回带 ctx 字段的 *Logger，自动注入 trace_id / user_id / tag / span。
//
// 用法：
//
//	log := logger.From(ctx)
//	log.Info("dispatch ok", "channel", ch.ID, "ms", 12.3)
//	log.Error("upstream failed", logger.Err(err), "url", url)
func From(ctx context.Context) *Logger {
	return &Logger{ctx: ctx, z: loggerFrom(ctx)}
}

// Skip 返回一个 caller 探测时额外跳过 n 层的 Logger 副本（不影响原 Logger）。
//
// 用于业务在统一封装里打日志时，把 caller 定位到真正的业务调用点。
// 注意：返回的是副本，原 Logger 不变（与 With 的派生语义保持一致）。
// 此前这里是就地修改 l.z，既与派生语义相反，并发下还有数据竞争，
// 且只影响 zap 自身的 caller，对本包的 _log_caller 完全无效。
func (l *Logger) Skip(n int) *Logger {
	if l == nil || l.z == nil {
		return nil
	}
	if n <= 0 {
		return l
	}
	return &Logger{ctx: l.ctx, z: l.z, skip: l.skip + n}
}

// Logger 是 zap.Logger 的轻包装，提供"key, value"风格的便利 API（slog 风格）。
type Logger struct {
	ctx context.Context
	z   *zap.Logger
	// skip 是 caller 探测时额外跳过的层数，由 Skip 累加。
	skip int
}

// S 兼容旧 mog 的 logger.Context(ctx) 调用。
func S(ctx context.Context) *Logger { return From(ctx) }

// Context 兼容老 mog 调用点：logger.Context(ctx).Info(...) 等价于 logger.From(ctx).Info(...)。
func Context(ctx context.Context) *Logger { return From(ctx) }

// Info 打印 info 级日志。同时支持两种调用风格：
//   - zap 风格：Info(msg, zap.String(...), zap.Int(...))，全部 args 都是 zap.Field；
//   - slog 风格：Info(msg, "key", value, "key2", value2)，args 按 key/value 解析。
//
// 自动注入 caller field，encoder 读这个 field 输出 file:line。
// 不依赖 zap 的 WithCaller，因此 logger.CallerSkip 不需要业务配置。
func (l *Logger) Info(msg string, args ...any) {
	if l == nil || l.z == nil {
		return
	}
	caller := addCallerField(2 + l.skip) // [addCallerField -> Info -> 业务]
	if fields, ok := tryAllFields(args); ok {
		fields = append([]zapcore.Field{caller}, fields...)
		l.z.Info(msg, fields...)
		return
	}
	extra := argsToFields(args)
	extra = append([]zapcore.Field{caller}, extra...)
	l.z.Info(msg, extra...)
}

// Warn 同 Info。
func (l *Logger) Warn(msg string, args ...any) {
	if l == nil || l.z == nil {
		return
	}
	caller := addCallerField(2 + l.skip)
	if fields, ok := tryAllFields(args); ok {
		fields = append([]zapcore.Field{caller}, fields...)
		l.z.Warn(msg, fields...)
		return
	}
	extra := argsToFields(args)
	extra = append([]zapcore.Field{caller}, extra...)
	l.z.Warn(msg, extra...)
}

// Error 同 Info。
func (l *Logger) Error(msg string, args ...any) {
	if l == nil || l.z == nil {
		return
	}
	caller := addCallerField(2 + l.skip)
	if fields, ok := tryAllFields(args); ok {
		fields = append([]zapcore.Field{caller}, fields...)
		l.z.Error(msg, fields...)
		return
	}
	extra := argsToFields(args)
	extra = append([]zapcore.Field{caller}, extra...)
	l.z.Error(msg, extra...)
}

// Fatal 同 Info。
func (l *Logger) Fatal(msg string, args ...any) {
	if l == nil || l.z == nil {
		return
	}
	caller := addCallerField(2 + l.skip)
	if fields, ok := tryAllFields(args); ok {
		fields = append([]zapcore.Field{caller}, fields...)
		l.z.Fatal(msg, fields...)
		return
	}
	extra := argsToFields(args)
	extra = append([]zapcore.Field{caller}, extra...)
	l.z.Fatal(msg, extra...)
}

// Debug 同 Info。
func (l *Logger) Debug(msg string, args ...any) {
	if l == nil || l.z == nil {
		return
	}
	caller := addCallerField(2 + l.skip)
	if fields, ok := tryAllFields(args); ok {
		fields = append([]zapcore.Field{caller}, fields...)
		l.z.Debug(msg, fields...)
		return
	}
	extra := argsToFields(args)
	extra = append([]zapcore.Field{caller}, extra...)
	l.z.Debug(msg, extra...)
}

// tryAllFields 检查 args 是否全部为 zap.Field；是则直接转 []zap.Field 透传。
// 这是为了兼容老 mog 中 "Logger.Info(msg, fields...)" 的调用风格，
// 避免被误识别为 slog key/value 解析导致 Field 结构体被反射输出。
func tryAllFields(args []any) ([]zap.Field, bool) {
	if len(args) == 0 {
		return nil, true
	}
	out := make([]zap.Field, 0, len(args))
	for _, a := range args {
		f, ok := a.(zapcore.Field)
		if !ok {
			return nil, false
		}
		out = append(out, f)
	}
	return out, true
}

// With 派生带附加字段的 Logger（不影响源 logger）。
func (l *Logger) With(args ...any) *Logger {
	if l == nil || l.z == nil {
		return nil
	}
	return &Logger{ctx: l.ctx, z: l.z.With(argsToFields(args)...), skip: l.skip}
}

// Err 辅助：把任意 error 转为 zap.Error 字段。
// 与直接传 error 不同，Err 允许 nil 不入参。
func Err(err error) zap.Field {
	return zap.Error(err)
}

// InfoF 等同 Info(msg, fields...) —— 给持有 []zap.Field 的调用点使用。
// 老代码最常见的写法就是 logger.Context(ctx).Info(msg, fields...)，
// 保留这组方法可避免大量手工展开。
//
// 与 Info 一样注入 caller field：[addCallerField -> InfoF -> 业务]，
// 否则访问日志 / recovery / ginx 错误日志这些主要出口都会缺调用点位置。
func (l *Logger) InfoF(msg string, fields ...zap.Field) {
	if l == nil || l.z == nil {
		return
	}
	l.z.Info(msg, append([]zap.Field{addCallerField(2 + l.skip)}, fields...)...)
}

func (l *Logger) DebugF(msg string, fields ...zap.Field) {
	if l == nil || l.z == nil {
		return
	}
	l.z.Debug(msg, append([]zap.Field{addCallerField(2 + l.skip)}, fields...)...)
}

func (l *Logger) WarnF(msg string, fields ...zap.Field) {
	if l == nil || l.z == nil {
		return
	}
	l.z.Warn(msg, append([]zap.Field{addCallerField(2 + l.skip)}, fields...)...)
}

func (l *Logger) ErrorF(msg string, fields ...zap.Field) {
	if l == nil || l.z == nil {
		return
	}
	l.z.Error(msg, append([]zap.Field{addCallerField(2 + l.skip)}, fields...)...)
}

// argsToFields 将 key/value 风格的 args 转 zap.Field 列表。
// 参数按 key/value 成对出现：
//   - key 必须是 string；不是 string 时用它的字面量形式作为 key（不再整对丢弃）；
//   - 元素个数为奇数时，最后一个被当作 key，value 视为 nil；
//   - 当 value 是 zap.Field 时直接透传；
//   - 当 value 是 error 时转 zap.Error（不会因 nil panic）；
//   - 其余走 anyToField。
func argsToFields(args []any) []zap.Field {
	if len(args) == 0 {
		return nil
	}
	out := make([]zap.Field, 0, len(args)/2+1)
	for i := 0; i < len(args); i += 2 {
		var (
			k string
			v any
		)
		if i+1 < len(args) {
			if s, ok := args[i].(string); ok {
				k = s
			} else {
				k = fmt.Sprintf("%v", args[i])
			}
			v = args[i+1]
		} else {
			k = fmt.Sprintf("%v", args[i])
		}
		if k == "" {
			continue
		}
		if f, ok := v.(zap.Field); ok {
			out = append(out, f)
			continue
		}
		// error 特化：让 From(ctx).Info(..., "err", err) 更顺手
		if e, ok := v.(error); ok {
			if e == nil {
				continue
			}
			out = append(out, zap.Error(e))
			continue
		}
		out = append(out, anyToField(k, v))
	}
	return out
}
