package logger

import (
	"errors"
	"sync"
	"sync/atomic"

	"go.uber.org/zap/zapcore"
)

// multiCore 把多个 zapcore.Core 合并为单个 Core。
type multiCore struct {
	mu    sync.RWMutex
	cores []*coreEntry
}

type coreEntry struct {
	// disabled 用指针共享：With 派生出的副本与原 core 指向同一开关，
	// 对原 core 的 DisableSink 能实时作用到派生副本。
	disabled *atomic.Bool
	core     zapcore.Core
}

// Multi 把多个 core 组合为单个 core。空入参返回 nop。
//
// 即使只有一个 sink 也返回 multiCore：直接返回裸 core 会让 DisableSink /
// EnableSink / SinkCount 全部失效（类型断言失败），调用方无法按 sink 开关。
func Multi(cores ...zapcore.Core) zapcore.Core {
	mc := &multiCore{}
	for _, c := range cores {
		if c == nil {
			continue
		}
		mc.cores = append(mc.cores, &coreEntry{core: c, disabled: new(atomic.Bool)})
	}
	if len(mc.cores) == 0 {
		return zapcore.NewNopCore()
	}
	return mc
}

// Enabled 实现 zapcore.LevelEnabler。
// 返回 true 即说明至少一个 sink 在该 level 上生效。
func (m *multiCore) Enabled(lvl zapcore.Level) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for i := range m.cores {
		if m.cores[i].disabled.Load() {
			continue
		}
		if m.cores[i].core.Enabled(lvl) {
			return true
		}
	}
	return false
}

// With 派生带附加字段的 multiCore。
func (m *multiCore) With(fields []zapcore.Field) zapcore.Core {
	m.mu.RLock()
	sinks := m.cores
	m.mu.RUnlock()

	cloned := make([]*coreEntry, len(sinks))
	for i, e := range sinks {
		// 共享 disabled 指针：派生后被关掉的 sink 不会复活，
		// 原 core 上开关也能实时反映到派生副本。
		cloned[i] = &coreEntry{core: e.core.With(fields), disabled: e.disabled}
	}
	return &multiCore{cores: cloned}
}

// Check 把 entry 派发给所有启用且 level 满足的 core。
func (m *multiCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	m.mu.RLock()
	sinks := m.cores
	m.mu.RUnlock()

	for i := range sinks {
		if sinks[i].disabled.Load() {
			continue
		}
		if sinks[i].core.Enabled(ent.Level) {
			ce = ce.AddCore(ent, sinks[i].core)
		}
	}
	return ce
}

// Write 向所有 sink 写日志。
func (m *multiCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	m.mu.RLock()
	sinks := m.cores
	m.mu.RUnlock()

	var errs []error
	for i := range sinks {
		if sinks[i].disabled.Load() {
			continue
		}
		if err := sinks[i].core.Write(ent, fields); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Sync 同步所有 sink。
func (m *multiCore) Sync() error {
	m.mu.RLock()
	sinks := m.cores
	m.mu.RUnlock()

	var errs []error
	for i := range sinks {
		if sinks[i].disabled.Load() {
			continue
		}
		if err := sinks[i].core.Sync(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// DisableSink 关闭指定顺序的 sink。
func DisableSink(c zapcore.Core, idx int) bool {
	mc, ok := c.(*multiCore)
	if !ok {
		return false
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if idx < 0 || idx >= len(mc.cores) {
		return false
	}
	before := mc.cores[idx].disabled.Load()
	mc.cores[idx].disabled.Store(true)
	return !before
}

// EnableSink 重新启用指定 sink。
func EnableSink(c zapcore.Core, idx int) bool {
	mc, ok := c.(*multiCore)
	if !ok {
		return false
	}
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if idx < 0 || idx >= len(mc.cores) {
		return false
	}
	before := mc.cores[idx].disabled.Load()
	mc.cores[idx].disabled.Store(false)
	return before
}

// SinkCount 返回 multiCore 的 sink 数量。
func SinkCount(c zapcore.Core) int {
	mc, ok := c.(*multiCore)
	if !ok {
		return 0
	}
	mc.mu.RLock()
	defer mc.mu.RUnlock()
	return len(mc.cores)
}
