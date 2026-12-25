package logger

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/buffer"
	"go.uber.org/zap/zapcore"
)

// ANSI 颜色常量。
const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiRed     = "\x1b[31m"
	ansiGreen   = "\x1b[32m"
	ansiYellow  = "\x1b[33m"
	ansiBlue    = "\x1b[34m"
	ansiMagenta = "\x1b[35m"
	ansiCyan    = "\x1b[36m"
	ansiGray    = "\x1b[90m"
)

// globalColorFlag 0 = auto、1 = on、-1 = off；Init() 自动设置。
var globalColorFlag atomic.Int32

func setColorMode(mode string) {
	switch mode {
	case "on":
		globalColorFlag.Store(1)
	case "off":
		globalColorFlag.Store(-1)
	default:
		if isTerminal(os.Stdout) {
			globalColorFlag.Store(1)
		} else {
			globalColorFlag.Store(-1)
		}
	}
}

func useColor() bool { return globalColorFlag.Load() == 1 }

func color(text, c string) string {
	if !useColor() {
		return text
	}
	return c + text + ansiReset
}

// isTerminal 简单判断 stdout 是否 tty。
func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	stat, err := f.Stat()
	if err != nil {
		return false
	}
	return (stat.Mode() & os.ModeCharDevice) != 0
}

func levelColor(l zapcore.Level) string {
	switch l {
	case zapcore.DebugLevel:
		return ansiGray
	case zapcore.InfoLevel:
		return ansiBlue
	case zapcore.WarnLevel:
		return ansiYellow
	case zapcore.ErrorLevel:
		return ansiRed
	case zapcore.DPanicLevel, zapcore.PanicLevel, zapcore.FatalLevel:
		return ansiMagenta
	}
	return ansiReset
}

// ConsoleEncoder 自研控制台编码器：彩色 + 单行紧凑 + span 缩进。
// 同时实现 zapcore.Encoder 完整接口（Clone / EncodeEntry / ObjectEncoder）。
type ConsoleEncoder struct {
	pool       buffer.Pool
	theme      string
	timeLayout string
	// fields 是 With() 附加的字段（trace_id / user_id / tag / span 等）。
	// zap 的 ioCore.With 走 f.AddTo(clone.enc)，不会经过 EncodeEntry 的
	// fields 参数，所以必须在这里攒下来，在 EncodeEntry 里合并输出。
	fields []zapcore.Field
}

// NewConsoleEncoder 构造控制台编码器。
func NewConsoleEncoder(theme, timeLayout string) zapcore.Encoder {
	if theme == "" {
		theme = "default"
	}
	if timeLayout == "" {
		timeLayout = "15:04:05.000"
	}
	return &ConsoleEncoder{
		pool:       buffer.NewPool(),
		theme:      theme,
		timeLayout: timeLayout,
	}
}

// Clone 实现 zapcore.Encoder。
func (e *ConsoleEncoder) Clone() zapcore.Encoder {
	clone := &ConsoleEncoder{
		// buffer.Pool 内部是指针，拷贝安全：克隆体共用同一个池，
		// 避免每次 Clone 都新建一个池（写入路径上的额外分配）。
		pool:       e.pool,
		theme:      e.theme,
		timeLayout: e.timeLayout,
	}
	if len(e.fields) > 0 {
		clone.fields = make([]zapcore.Field, len(e.fields))
		copy(clone.fields, e.fields)
	}
	return clone
}

// EncodeEntry 实现 zapcore.Encoder。
//
// 输出顺序：time | level | indent span | msg-or-span | kvs | caller
func (e *ConsoleEncoder) EncodeEntry(ent zapcore.Entry, fields []zapcore.Field) (*buffer.Buffer, error) {
	// With() 附加字段在前、本次调用字段在后，与 zap 内置 encoder 的顺序一致。
	if len(e.fields) > 0 {
		merged := make([]zapcore.Field, 0, len(e.fields)+len(fields))
		merged = append(merged, e.fields...)
		merged = append(merged, fields...)
		fields = merged
	}

	buf := e.pool.Get()

	buf.AppendString(ent.Time.Format(e.timeLayout))
	buf.AppendByte(' ')

	levelStr := strings.ToUpper(ent.Level.CapitalString())
	switch e.theme {
	case "minimal":
		buf.AppendString(levelStr)
	case "bright":
		// bright：级别加粗，扫一眼就能看到关键行。
		buf.AppendString(color(padRight(levelStr, 5), ansiBold+levelColor(ent.Level)))
	default:
		buf.AppendString(color(padRight(levelStr, 5), levelColor(ent.Level)))
	}
	buf.AppendByte(' ')

	depth := int32(0)
	spanName := ""
	for _, f := range fields {
		switch f.Key {
		case "span_depth":
			if f.Type == zapcore.Int32Type || f.Type == zapcore.Int64Type {
				depth = int32(f.Integer)
			}
		case "span":
			spanName = f.String
		}
	}

	if spanName != "" {
		if depth > 0 {
			writeIndent(buf, depth)
		}
		if useColor() {
			buf.AppendString(color(spanName, ansiCyan+ansiBold))
		} else {
			buf.AppendString(spanName)
		}
	} else {
		writeMessage(buf, ent.Message)
	}

	for _, f := range fields {
		// Skip 类型的字段（如 zap.Skip()）本就不该出现在日志里。
		if f.Type == zapcore.SkipType {
			continue
		}
		if isFrameKey(f.Key) {
			continue
		}
		buf.AppendByte(' ')
		writeKV(buf, f)
	}

	// caller: 优先取业务注入的 _log_caller field；其次回退 zap 自动填充的 ent.Caller。
	callerShort := ""
	if cf, ok := extractCaller(fields); ok {
		if cv, ok := cf.Interface.(callerFieldValue); ok {
			callerShort = trimCallerPath(cv.file, cv.line)
		}
	} else if ent.Caller.Defined {
		callerShort = trimCallerPath(ent.Caller.File, ent.Caller.Line)
	}
	if callerShort != "" {
		buf.AppendByte(' ')
		if useColor() {
			buf.AppendString(color(callerShort, ansiDim))
		} else {
			buf.AppendString(callerShort)
		}
	}

	if ent.Stack != "" && ent.Level >= zapcore.ErrorLevel {
		buf.AppendByte('\n')
		buf.AppendString(ent.Stack)
	}

	buf.AppendByte('\n')
	return buf, nil
}

// ===== ObjectEncoder 接口实现 =====
//
// 这些方法不能是 no-op：zap 的 ioCore.With 通过 f.AddTo(clone.enc) 注入附加字段，
// 若把它们吃掉，logger.From(ctx) 的 trace_id / user_id / tag / span 与
// Logger.With(...) 的字段在 console 端会全部丢失（JSON 端正常，两端不一致）。
// 统一做法是把字段攒进 e.fields，由 EncodeEntry 合并渲染。

func (e *ConsoleEncoder) AddArray(key string, marshaler zapcore.ArrayMarshaler) error {
	e.fields = append(e.fields, zap.Array(key, marshaler))
	return nil
}

func (e *ConsoleEncoder) AddObject(key string, marshaler zapcore.ObjectMarshaler) error {
	e.fields = append(e.fields, zap.Object(key, marshaler))
	return nil
}

// OpenNamespace 在 console 端不展开命名空间，字段仍按原 key 输出。
func (e *ConsoleEncoder) OpenNamespace(key string) {}

func (e *ConsoleEncoder) AddBinary(key string, value []byte) {
	e.fields = append(e.fields, zap.Binary(key, value))
}
func (e *ConsoleEncoder) AddByteString(key string, value []byte) {
	e.fields = append(e.fields, zap.ByteString(key, value))
}
func (e *ConsoleEncoder) AddBool(key string, value bool) {
	e.fields = append(e.fields, zap.Bool(key, value))
}
func (e *ConsoleEncoder) AddComplex128(key string, value complex128) {
	e.fields = append(e.fields, zap.Complex128(key, value))
}
func (e *ConsoleEncoder) AddComplex64(key string, value complex64) {
	e.fields = append(e.fields, zap.Complex64(key, value))
}
func (e *ConsoleEncoder) AddDuration(key string, value time.Duration) {
	e.fields = append(e.fields, zap.Duration(key, value))
}
func (e *ConsoleEncoder) AddFloat64(key string, value float64) {
	e.fields = append(e.fields, zap.Float64(key, value))
}
func (e *ConsoleEncoder) AddFloat32(key string, value float32) {
	e.fields = append(e.fields, zap.Float32(key, value))
}
func (e *ConsoleEncoder) AddInt(key string, value int) {
	e.fields = append(e.fields, zap.Int(key, value))
}
func (e *ConsoleEncoder) AddInt64(key string, value int64) {
	e.fields = append(e.fields, zap.Int64(key, value))
}
func (e *ConsoleEncoder) AddInt32(key string, value int32) {
	e.fields = append(e.fields, zap.Int32(key, value))
}
func (e *ConsoleEncoder) AddInt16(key string, value int16) {
	e.fields = append(e.fields, zap.Int16(key, value))
}
func (e *ConsoleEncoder) AddInt8(key string, value int8) {
	e.fields = append(e.fields, zap.Int8(key, value))
}
func (e *ConsoleEncoder) AddString(key, value string) {
	e.fields = append(e.fields, zap.String(key, value))
}
func (e *ConsoleEncoder) AddTime(key string, value time.Time) {
	e.fields = append(e.fields, zap.Time(key, value))
}
func (e *ConsoleEncoder) AddUint(key string, value uint) {
	e.fields = append(e.fields, zap.Uint(key, value))
}
func (e *ConsoleEncoder) AddUint64(key string, value uint64) {
	e.fields = append(e.fields, zap.Uint64(key, value))
}
func (e *ConsoleEncoder) AddUint32(key string, value uint32) {
	e.fields = append(e.fields, zap.Uint32(key, value))
}
func (e *ConsoleEncoder) AddUint16(key string, value uint16) {
	e.fields = append(e.fields, zap.Uint16(key, value))
}
func (e *ConsoleEncoder) AddUint8(key string, value uint8) {
	e.fields = append(e.fields, zap.Uint8(key, value))
}
func (e *ConsoleEncoder) AddUintptr(key string, value uintptr) {
	e.fields = append(e.fields, zap.Uintptr(key, value))
}
func (e *ConsoleEncoder) AddReflected(key string, value interface{}) error {
	e.fields = append(e.fields, zap.Any(key, value))
	return nil
}

// ===== helper =====

// isFrameKey 判断字段是否已被 EncodeEntry 单独渲染过（span 名 / 缩进 / caller），
// 命中则不再作为 kv 重复输出。其余字段（trace_id / user_id / tag / span_parent /
// span_children / cost_ms 等）都应正常输出——它们正是排查问题需要的关联信息。
func isFrameKey(key string) bool {
	switch key {
	case "span", "span_depth", callerFieldKey:
		return true
	}
	return false
}

// writeMessage 把 msg 写到 buf；开启颜色时：
//   - 连续匹配 msg 开头的 [...] 标签用 cyan+bold（强提示）；
//   - 剩余正文不染色，用终端默认色。
//   - 关闭颜色时按原文输出。
//
// 例子：
//
//	msg = "[downstream] 请求 (claude-code → MoGo)"
//	输出 = "\x1b[1;36m[downstream]\x1b[0m 请求 (claude-code → MoGo)"
//
// 这让业务前缀一眼可见，同时 msg 主体不灰化，保留可读性。
func writeMessage(buf *buffer.Buffer, msg string) {
	if !useColor() {
		buf.AppendString(msg)
		return
	}
	i := 0
	// 匹配 msg 开头的 [...] 标签，允许连续多个。
	for i < len(msg) {
		if msg[i] == ' ' || msg[i] == '\t' {
			break
		}
		if msg[i] != '[' {
			break
		}
		end := strings.IndexByte(msg[i:], ']')
		if end < 0 {
			break
		}
		tag := msg[i+1 : i+end]
		if tag == "" || strings.TrimSpace(tag) == "" {
			break
		}
		full := msg[i : i+end+1]
		buf.AppendString(color(full, ansiCyan+ansiBold))
		i += end + 1
		// 标签后允许一个空格分隔（连续标签也能匹配 [a][b]）。
		if i < len(msg) && msg[i] == ' ' {
			i++
		}
	}
	rest := msg[i:]
	// 正文保持默认颜色，不染色，避免整体发灰。
	if rest != "" {
		buf.AppendString(rest)
	}
}

func writeIndent(buf *buffer.Buffer, depth int32) {
	for i := int32(0); i < depth; i++ {
		buf.AppendString("  ")
	}
	buf.AppendString("└─ ")
}

// writeKV 渲染一个 key=value。
//
// 各 FieldType 的载荷位置不一样，处理错了就会输出空值或重复前缀：
//   - StringType  → f.String
//   - 整数类型     → f.Integer
//   - Float64Type → f.Integer 里是 float64 的位模式
//   - Float32Type → f.Integer 里是 float32 的位模式
//   - DurationType→ f.Integer 里是纳秒数（f.Interface 为 nil）
//   - ErrorType   → f.Interface
//   - TimeType    → f.Interface
func writeKV(buf *buffer.Buffer, f zapcore.Field) {
	buf.AppendString(f.Key)
	buf.AppendByte('=')
	switch f.Type {
	case zapcore.StringType:
		buf.AppendString(color(quoteIfNeeded(f.String), ansiGreen))
	case zapcore.Int64Type, zapcore.Int32Type, zapcore.Int16Type, zapcore.Int8Type:
		buf.AppendString(color(strconv.FormatInt(f.Integer, 10), ansiYellow))
	case zapcore.Uint64Type, zapcore.Uint32Type, zapcore.Uint16Type, zapcore.Uint8Type, zapcore.UintptrType:
		buf.AppendString(color(strconv.FormatUint(uint64(f.Integer), 10), ansiYellow))
	case zapcore.Float64Type:
		buf.AppendString(color(floatStringFromBits(f.Integer), ansiYellow))
	case zapcore.Float32Type:
		buf.AppendString(color(float32StringFromBits(f.Integer), ansiYellow))
	case zapcore.BoolType:
		val := "false"
		if f.Integer == 1 {
			val = "true"
		}
		buf.AppendString(color(val, ansiCyan))
	case zapcore.ErrorType:
		// key= 前缀已经写过了，此前再输出 "error=" 会变成 "key=error=xxx"。
		if err, ok := f.Interface.(error); ok && err != nil {
			buf.AppendString(color(err.Error(), ansiRed))
		} else {
			buf.AppendString(color("<nil>", ansiRed))
		}
	case zapcore.DurationType:
		// zap.Duration 把纳秒数放在 f.Integer，f.Interface 是 nil。
		buf.AppendString(color(time.Duration(f.Integer).String(), ansiYellow))
	case zapcore.TimeType:
		if t, ok := f.Interface.(time.Time); ok {
			buf.AppendString(color(t.Format(time.RFC3339), ansiCyan))
		} else {
			buf.AppendString(color("<nil>", ansiCyan))
		}
	default:
		if b, err := json.Marshal(anyFromField(f)); err == nil {
			_, _ = buf.Write(b)
			return
		}
		buf.AppendString(fmt.Sprintf("%v", anyFromField(f)))
	}
}

// quoteIfNeeded 仅当 string 含空格或 '="' 时加双引号。
func quoteIfNeeded(s string) string {
	if s == "" {
		return `""`
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= ' ' || c == '"' || c == '=' {
			return `"` + s + `"`
		}
	}
	return s
}

func padRight(s string, w int) string {
	if len(s) >= w {
		return s
	}
	return s + strings.Repeat(" ", w-len(s))
}

// trimCallerPath 取出 caller 文件的末两段路径（目录/文件名）。
// 例：/home/x/proj/mog/middleware/logger.go → middleware/logger.go:42
func trimCallerPath(file string, line int) string {
	if file == "" {
		return ""
	}
	base := file
	dir := ""
	if i := strings.LastIndex(file, "/"); i >= 0 {
		dir = file[:i]
		base = file[i+1:]
		if j := strings.LastIndex(dir, "/"); j >= 0 {
			dir = dir[j+1:]
		}
	}
	if dir != "" {
		base = dir + "/" + base
	}
	return fmt.Sprintf("%s:%d", base, line)
}

func floatStringFromBits(bits int64) string {
	f := math.Float64frombits(uint64(bits))
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Sprintf("%f", f)
	}
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%g", f)
}

func float32StringFromBits(bits int64) string {
	f := math.Float32frombits(uint32(bits))
	if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
		return fmt.Sprintf("%f", f)
	}
	if f == float32(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%g", f)
}

func anyFromField(f zapcore.Field) any {
	if f.Interface != nil {
		return f.Interface
	}
	switch f.Type {
	case zapcore.StringType:
		return f.String
	case zapcore.Int64Type, zapcore.Int32Type, zapcore.Int16Type, zapcore.Int8Type:
		return f.Integer
	case zapcore.Uint64Type, zapcore.Uint32Type, zapcore.Uint16Type, zapcore.Uint8Type, zapcore.UintptrType:
		return uint64(f.Integer)
	case zapcore.Float64Type:
		return math.Float64frombits(uint64(f.Integer))
	case zapcore.Float32Type:
		return math.Float32frombits(uint32(f.Integer))
	case zapcore.BoolType:
		return f.Integer == 1
	case zapcore.DurationType:
		return time.Duration(f.Integer)
	}
	return nil
}
