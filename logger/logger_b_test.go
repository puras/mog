package logger

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// span 的 Set / Err / End 可能被业务并发调用：修复前 fields 与 err 无锁保护，
// 属于数据竞争（配合 -race 运行本用例）。
func TestSpan_ConcurrentSetErrEnd(t *testing.T) {
	w := &captureWriter{}
	defer installJSONLogger(w, zapcore.DebugLevel)()

	ctxRoot, root := Start(context.Background(), "root")

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, sp := Start(ctxRoot, "child")
			for j := 0; j < 20; j++ {
				sp.Set("k", j)
			}
			sp.Err(errBoom{})
			sp.End()
		}()
	}
	wg.Wait()
	root.End()
}

// span 结束日志要带上 ctx 字段（trace_id / user_id / tag），
// 否则链路信息在 span 结束那一行断掉。
func TestSpan_EndCarriesCtxFields(t *testing.T) {
	w := &captureWriter{}
	defer installJSONLogger(w, zapcore.DebugLevel)()

	ctx := NewTraceId(context.Background(), "trace-span")
	ctx = NewUserId(ctx, "u-1")
	ctx = NewTag(ctx, TagKeyRequest)

	_, sp := Start(ctx, "svc")
	sp.End()

	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(w.String())), &m); err != nil {
		t.Fatalf("解析日志失败: %v (%s)", err, w.String())
	}
	if m["trace_id"] != "trace-span" || m["user_id"] != "u-1" || m["tag"] != TagKeyRequest {
		t.Errorf("span 结束日志缺少 ctx 字段: %+v", m)
	}
	if m["span"] != "svc" {
		t.Errorf("span 结束日志缺少 span 名: %+v", m)
	}
	// span 自己输出 span 字段，ctx 里不应再带一份。
	if _, dup := m["span_depth"]; !dup {
		t.Errorf("span 结束日志应带 span_depth: %+v", m)
	}
}

// 只有一个 sink 时也必须返回 multiCore：否则 DisableSink / SinkCount 全部失效。
func TestMultiCore_SingleSink(t *testing.T) {
	w := &captureWriter{}
	enc := zapcore.NewJSONEncoder(jsonEncoderConfig(false))
	c1 := zapcore.NewCore(enc, zapcore.AddSync(w), zapcore.DebugLevel)

	tee := Multi(c1)
	if got := SinkCount(tee); got != 1 {
		t.Fatalf("SinkCount = %d, want 1", got)
	}
	if !DisableSink(tee, 0) {
		t.Fatal("单 sink 时 DisableSink 应生效")
	}

	prev := L()
	defer SetGlobal(prev)
	SetGlobal(zap.New(tee))

	From(context.Background()).Info("blocked")
	if strings.Contains(w.String(), "blocked") {
		t.Errorf("被禁用的 sink 不应收到日志: %s", w.String())
	}

	if !EnableSink(tee, 0) {
		t.Fatal("EnableSink 应生效")
	}
	From(context.Background()).Info("allowed")
	if !strings.Contains(w.String(), "allowed") {
		t.Errorf("重新启用后应收到日志: %s", w.String())
	}
}

// With 派生的 core 必须继承 disabled 状态，且与原 core 共享开关。
func TestMultiCore_WithKeepsDisabled(t *testing.T) {
	w1, w2 := &captureWriter{}, &captureWriter{}
	enc := zapcore.NewJSONEncoder(jsonEncoderConfig(false))
	c1 := zapcore.NewCore(enc, zapcore.AddSync(w1), zapcore.DebugLevel)
	c2 := zapcore.NewCore(enc, zapcore.AddSync(w2), zapcore.DebugLevel)

	tee := Multi(c1, c2)
	derived := tee.With([]zapcore.Field{zap.String("k", "v")})

	if !DisableSink(tee, 0) {
		t.Fatal("DisableSink 应生效")
	}

	prev := L()
	defer SetGlobal(prev)
	SetGlobal(zap.New(derived))

	From(context.Background()).Info("only-second")
	if strings.Contains(w1.String(), "only-second") {
		t.Errorf("被禁用的 sink 经 With 派生后复活了: %s", w1.String())
	}
	if !strings.Contains(w2.String(), "only-second") {
		t.Errorf("未禁用的 sink 未收到日志: %s", w2.String())
	}
}

// console 端对 error / duration / float32 的渲染此前全是错的：
// error 出现 "error=error=" 前缀，duration 与 float32 直接不输出。
func TestConsoleEncoder_RendersTypedFields(t *testing.T) {
	setColorMode("off")
	defer setColorMode("auto")

	enc := NewConsoleEncoder("default", "15:04:05.000")
	buf, err := enc.EncodeEntry(zapcore.Entry{
		Level:   zapcore.InfoLevel,
		Message: "msg",
		Time:    time.Now(),
	}, []zapcore.Field{
		zap.Error(errBoom{}),
		zap.Duration("dur", 1500*time.Millisecond),
		zap.Float32("f32", 1.5),
		zap.Skip(),
	})
	if err != nil {
		t.Fatalf("EncodeEntry 失败: %v", err)
	}
	defer buf.Free()

	out := buf.String()
	if strings.Contains(out, "error=error=") {
		t.Errorf("error 字段前缀重复: %s", out)
	}
	if !strings.Contains(out, "error=boom") {
		t.Errorf("error 字段未正确渲染: %s", out)
	}
	if !strings.Contains(out, "dur=1.5s") {
		t.Errorf("duration 字段未正确渲染: %s", out)
	}
	if !strings.Contains(out, "f32=1.5") {
		t.Errorf("float32 字段未正确渲染: %s", out)
	}
	if strings.Contains(out, " =") {
		t.Errorf("Skip 字段不应出现在输出里: %s", out)
	}
}

// argsToFields：非字符串 key 不应整对丢弃；奇数个参数时最后一个作为 key。
func TestArgsToFields_OddArgsAndNonStringKey(t *testing.T) {
	fields := argsToFields([]any{"k", "v", 42, "x", "odd"})
	if len(fields) != 3 {
		t.Fatalf("字段数 = %d, want 3: %+v", len(fields), fields)
	}
	if fields[0].Key != "k" || fields[0].String != "v" {
		t.Errorf("第 1 个字段 = %+v, want k=v", fields[0])
	}
	if fields[1].Key != "42" || fields[1].String != "x" {
		t.Errorf("第 2 个字段 = %+v, want 42=x", fields[1])
	}
	if fields[2].Key != "odd" {
		t.Errorf("第 3 个字段 = %+v, want key=odd", fields[2])
	}
}

// caller 路径应保留「目录/文件名」两段，便于定位同名文件。
func TestTrimCallerPath(t *testing.T) {
	if got, want := trimCallerPath("/home/u/proj/mog/middleware/logger.go", 42), "middleware/logger.go:42"; got != want {
		t.Errorf("trimCallerPath = %q, want %q", got, want)
	}
	if got, want := trimCallerPath("logger.go", 7), "logger.go:7"; got != want {
		t.Errorf("trimCallerPath = %q, want %q", got, want)
	}
}

// 重复 Init 必须释放上一轮的文件句柄，且 cleanup 幂等、互不误伤。
func TestInit_RepeatedInitReleasesPreviousFile(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.log")
	p2 := filepath.Join(dir, "b.log")

	cleanup1, err := InitWithConfig(Config{
		Level:   zapcore.InfoLevel,
		Console: ConsoleSink{Enable: false},
		File:    FileSink{Enable: true, Path: p1},
	})
	if err != nil {
		t.Fatalf("第一次 Init 失败: %v", err)
	}

	cleanup2, err := InitWithConfig(Config{
		Level:   zapcore.InfoLevel,
		Console: ConsoleSink{Enable: false},
		File:    FileSink{Enable: true, Path: p2},
	})
	if err != nil {
		t.Fatalf("第二次 Init 失败: %v", err)
	}

	// 第一次的 cleanup 仍然幂等，且不能把第二次的全局 logger 顶掉。
	cleanup1()
	cleanup1()

	From(context.Background()).Info("after-reinit")
	cleanup2()

	data, err := os.ReadFile(p2)
	if err != nil {
		t.Fatalf("读取日志文件失败: %v", err)
	}
	if !strings.Contains(string(data), "after-reinit") {
		t.Errorf("第二次 Init 后的日志未写入 %s: %s", p2, data)
	}
}

// sink 的 MinLevel 必须能显式覆盖全局级别（包括显式 Debug）。
func TestInit_SinkMinLevelOverridesGlobal(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.log")
	debug := zapcore.DebugLevel

	cleanup, err := InitWithConfig(Config{
		Level:   zapcore.InfoLevel,
		Console: ConsoleSink{Enable: false},
		File:    FileSink{Enable: true, Path: p, MinLevel: &debug},
	})
	if err != nil {
		t.Fatalf("Init 失败: %v", err)
	}

	From(context.Background()).Debug("debug-line")
	cleanup()

	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读取日志文件失败: %v", err)
	}
	if !strings.Contains(string(data), "debug-line") {
		t.Errorf("显式 Debug 级别未生效: %s", data)
	}
}

// stacktrace=none 时不应输出堆栈。
func TestInit_StacktraceNone(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "d.log")

	cleanup, err := InitWithConfig(Config{
		Level:      zapcore.InfoLevel,
		Stacktrace: "none",
		Console:    ConsoleSink{Enable: false},
		File:       FileSink{Enable: true, Path: p},
	})
	if err != nil {
		t.Fatalf("Init 失败: %v", err)
	}

	From(context.Background()).Error("boom-error")
	cleanup()

	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读取日志文件失败: %v", err)
	}
	if strings.Contains(string(data), "\"stack\"") {
		t.Errorf("stacktrace=none 时不应输出堆栈: %s", data)
	}
}

// 非法的配置要直接报错，而不是静默按默认值跑。
func TestInit_RejectsInvalidConfig(t *testing.T) {
	if _, err := InitWithConfig(Config{Level: zapcore.Level(99)}); err == nil {
		t.Error("非法 level 应报错")
	}
	if _, err := InitWithConfig(Config{Level: zapcore.InfoLevel, Console: ConsoleSink{Color: "rainbow"}}); err == nil {
		t.Error("非法 color 应报错")
	}
	if _, err := InitWithConfig(Config{Level: zapcore.InfoLevel, Console: ConsoleSink{Theme: "neon"}}); err == nil {
		t.Error("非法 theme 应报错")
	}
	if _, err := InitWithConfig(Config{Level: zapcore.InfoLevel, Stacktrace: "sometimes"}); err == nil {
		t.Error("非法 stacktrace 应报错")
	}
}

// Skip 返回副本，不能就地改原 Logger。
func TestLogger_SkipReturnsCopy(t *testing.T) {
	l := From(context.Background())
	l2 := l.Skip(1)
	if l2 == l {
		t.Fatal("Skip 应返回新对象")
	}
	if l.skip != 0 {
		t.Errorf("原 Logger 的 skip 被改成 %d", l.skip)
	}
	if l2.skip != 1 {
		t.Errorf("派生 Logger 的 skip = %d, want 1", l2.skip)
	}
}
