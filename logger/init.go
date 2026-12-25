package logger

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	lumberjack "gopkg.in/natefinch/lumberjack.v2"
)

// mux 保护 Init 的全局状态（重复初始化、资源释放）。
var mux sync.Mutex

// initState 记录一轮初始化产生的资源，用于重复 Init 或 shutdown 时释放。
type initState struct {
	logger   *zap.Logger
	tee      zapcore.Core
	cleanups []func()
}

// release 先 flush 再关闭句柄：顺序反了会把日志 flush 到已关闭的文件上。
func (s *initState) release() {
	if s == nil {
		return
	}
	if s.tee != nil {
		_ = s.tee.Sync()
	}
	for _, fn := range s.cleanups {
		fn()
	}
}

// current 记录当前生效的一轮初始化。
var current *initState

// Init 装载默认配置（info 级别、console on、file off），并替换 zap.Global。
// 多次调用安全；后调一次会释放前一次的全局 logger 与文件句柄。
func Init() (func(), error) {
	return InitWithConfig(defaultConfig())
}

// InitWithConfig 用指定 Config 装载。返回 shutdown() 关闭文件句柄。
//
// 重复调用是安全的：新一轮 Init 会先释放上一轮的文件句柄与全局 logger，
// 不会泄漏 lumberjack 句柄；返回的 shutdown() 幂等，且只释放自己那一轮。
func InitWithConfig(cfg Config) (func(), error) {
	if err := validateConfig(&cfg); err != nil {
		return nil, err
	}

	mux.Lock()
	defer mux.Unlock()

	// —— Color 设置 ——
	setColorMode(cfg.Console.Color)

	// —— 构造 console core ——
	var (
		cores    []zapcore.Core
		cleanups []func()
	)
	if cfg.Console.Enable {
		consoleCore := buildConsoleCore(cfg)
		cores = append(cores, consoleCore)
	}

	// —— 构造 file core ——
	// 先构建再释放旧的一轮：构建失败时旧 logger 仍然可用。
	if cfg.File.Enable {
		fileCore, cleanup, err := buildFileCore(cfg)
		if err != nil {
			return nil, err
		}
		if fileCore != nil {
			cores = append(cores, fileCore)
			if cleanup != nil {
				cleanups = append(cleanups, cleanup)
			}
		}
	}

	if len(cores) == 0 {
		// 没有任何 sink：装一个 Nop 防止业务 panic。
		cores = append(cores, zapcore.NewNopCore())
	}

	tee := Multi(cores...)

	// 堆栈开关可配置；默认（未设置）保持历史的 error 级别采集。
	opts := []zap.Option{}
	if lvl, enabled, err := parseStacktrace(cfg.Stacktrace); err == nil && enabled {
		opts = append(opts, zap.AddStacktrace(lvl))
	}
	// CallerSkip <= 0 表示业务侧不关心 caller 位置（默认）；
	// 这种情形直接关闭 caller 收集，避免 "failed to get caller" 警告。
	// CallerSkip > 0 才需要 WithCaller + AddCallerSkip 配合准确跳过。
	if cfg.CallerSkip > 0 {
		opts = append(opts,
			zap.WithCaller(true),
			zap.AddCallerSkip(cfg.CallerSkip),
		)
	}
	l := zap.New(tee, opts...)
	if cfg.Sampling > 0 {
		// thereafter=0：同一秒内同 msg 超过 Sampling 条后全部丢弃，
		// 即「每秒同 msg 最多打印 Sampling 条」。
		l = l.WithOptions(zap.WrapCore(func(c zapcore.Core) zapcore.Core {
			return zapcore.NewSampler(c, time.Second, cfg.Sampling, 0)
		}))
	}
	SetGlobal(l)

	// 新的一轮已经就绪，释放上一轮（重复 Init 时不再泄漏文件句柄）。
	if current != nil {
		current.release()
	}
	st := &initState{logger: l, tee: tee, cleanups: cleanups}
	current = st

	var once sync.Once
	return func() {
		once.Do(func() {
			mux.Lock()
			defer mux.Unlock()
			st.release()
			if current == st {
				current = nil
			}
			// 只有当全局 logger 还是本轮安装的那个时才清空，
			// 免得把调用方后来自己装的 logger 也顶掉。
			if L() == st.logger {
				SetGlobal(nil)
			}
		})
	}, nil
}

// validateConfig 校验配置，取值非法时直接报错而不是静默按默认值跑。
func validateConfig(cfg *Config) error {
	if cfg.Level < zapcore.DebugLevel || cfg.Level > zapcore.FatalLevel {
		return fmt.Errorf("logger: invalid level %d (want %d..%d)", cfg.Level, zapcore.DebugLevel, zapcore.FatalLevel)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Console.Color)) {
	case "", "auto", "on", "off":
	default:
		return fmt.Errorf("logger: invalid console color %q (want auto|on|off)", cfg.Console.Color)
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Console.Theme)) {
	case "", "default", "minimal", "bright":
	default:
		return fmt.Errorf("logger: invalid console theme %q (want default|minimal|bright)", cfg.Console.Theme)
	}
	if _, _, err := parseStacktrace(cfg.Stacktrace); err != nil {
		return err
	}
	return nil
}

// parseStacktrace 解析堆栈开关。
// 返回 (level, enabled, error)：none/off → enabled=false；空串等价于 error。
func parseStacktrace(s string) (zapcore.Level, bool, error) {
	switch v := strings.ToLower(strings.TrimSpace(s)); v {
	case "", "error":
		return zapcore.ErrorLevel, true, nil
	case "none", "off", "false":
		return zapcore.ErrorLevel, false, nil
	case "all":
		return zapcore.DebugLevel, true, nil
	default:
		lvl, err := ParseLevel(v)
		if err != nil {
			return zapcore.ErrorLevel, false, fmt.Errorf("logger: invalid stacktrace %q (want none|error|warn|info|debug|all)", s)
		}
		return lvl, true, nil
	}
}

func buildConsoleCore(cfg Config) zapcore.Core {
	lvl := cfg.Level
	if cfg.Console.MinLevel != nil {
		lvl = *cfg.Console.MinLevel
	}
	enc := NewConsoleEncoder(cfg.Console.Theme, cfg.Console.TimeLayout)
	w := zapcore.Lock(zapcore.AddSync(os.Stdout))
	return zapcore.NewCore(enc, w, lvl)
}

func buildFileCore(cfg Config) (zapcore.Core, func(), error) {
	if cfg.File.Path == "" {
		return nil, nil, nil
	}
	if err := os.MkdirAll(dirOf(cfg.File.Path), 0o755); err != nil {
		return nil, nil, err
	}
	w := &lumberjack.Logger{
		Filename:   cfg.File.Path,
		MaxSize:    cfg.File.MaxSize,
		MaxBackups: cfg.File.MaxBackups,
		MaxAge:     cfg.File.MaxAge,
		Compress:   cfg.File.Compress,
		LocalTime:  cfg.File.LocalTime,
	}
	lvl := cfg.Level
	if cfg.File.MinLevel != nil {
		lvl = *cfg.File.MinLevel
	}
	core := zapcore.NewCore(
		zapcore.NewJSONEncoder(jsonEncoderConfig(cfg.CallerSkip > 0)),
		zapcore.AddSync(w),
		lvl,
	)
	return core, func() { _ = w.Close() }, nil
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[:i]
		}
	}
	return "."
}
