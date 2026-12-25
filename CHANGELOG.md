# 变更日志

本文档记录 MoG 项目的所有重要变更。

格式基于 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/)，
版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [Unreleased]

## [0.1.6] - 2026-12-24

### Added
- `logger` 重写后的新能力：
  - console + file 双 sink，配置走 `[Logger.Console]` / `[Logger.File]` 子段；
  - console encoder 支持 `[xxx]` 标签 cyan+bold 染色、配色主题与时间格式；
  - 文件 sink 支持 MaxSize / MaxBackups / MaxAge / Compress / LocalTime（lumberjack）；
  - span 上下文（`logger/span.go`），可嵌套并随日志输出层级；
  - `Logger.Info` 等方法同时接受 slog 风格 key/value 与 `zap.Field`。
- `dbx.OrderByParams`：标识符白名单 + 方言引号，杜绝 ORDER BY 注入。
- `dbx.QueryOptions.RawOrderFields`：raw 排序表达式通道，支持 `CASE ... END`、函数调用、
  `NULLS LAST` 等无法用标识符正则描述的排序。raw 片段排在 `OrderFields` 之前，两者合并为
  一次 `ORDER BY`。`Expr` 不做校验（禁止接收 HTTP query 直传值），`Direction` 仍走白名单归一。
- `dbx.OrderByParams.DroppedFields()`：列出会被 `ToSQL` 静默丢弃的非法项，供调用方告警 / 自查。
- `dbx.WhereIn[T]` 泛型 helper：空切片直接跳过，避开 MySQL / PG 上 `IN ()` 语法错误。
- `dbx.GetTableName`：动态获取 model 表名。
- `dbx.ErrDisabled`：`[Storage.DataBase].Enable = false` 时的哨兵错误，调用方用
  `errors.Is(err, dbx.ErrDisabled)` 区分「没开库」与真正的开库失败。
- `middleware.AuthInfo{UserId, Role}` + `Inject(ctx)`：统一承载认证信息，后续扩展字段
  不影响 `Parse` 签名；配套新增 `contextx.NewRole` / `FromRole`。
- `config`：新增 `[Logger.Console]`、`[Logger.File]`、`Logger.Sampling` 配置。
- 补齐测试：`config`、`crud`、`server`、`web`、`logger`、`middleware`、`dbx` 均有新增用例
  （`crud`、`inject` 此前为零测试）。
- `logger`：堆栈开关可配置。新增 `logger.Config.Stacktrace` 与 `[Logger.Stacktrace]`，
  取值 `none` / `error` / `warn` / `info` / `debug`（别名 `all`），空值等价于 `error`。
- `logger`：sink 级级别可覆盖全局级别。`[Logger.Console.Level]` / `[Logger.File.Level]`
  为空时继承 `[Logger].Level`。
- `logger`：`Logger.Skip(n)` 真正生效（caller 额外跳过 n 层），用于统一封装里定位业务调用点。

### Changed
- **breaking** `logger` API 重写：`logger.Context(ctx)` 改为 `logger.From(ctx)`，
  格式化文本改用 `InfoF` / `ErrorF`；`logger.Init()` 不再接收 ctx。
- **breaking** `config` 的 `[Logger]` 结构变更：移除 `Debug` 字段，新增 `Console` / `File`
  子段（`File` 由匿名字段改为 `FileConfig` 类型）。
- **breaking** `middleware.AuthConfig.ParseUser` 改为 `Parse`，返回 `*middleware.AuthInfo`；
  `Parse` 为 nil 时启动即 panic（不再在请求中途 nil panic 或静默放行）。
- **breaking** `server.Start` 第三参与 `ServerParam.ParseCurrentUser` 签名改为
  `func(*gin.Context) (*middleware.AuthInfo, error)`。
- **breaking** `dbx.InitDB`：`Enable=false` 时从返回 `(nil, nil, nil)` 改为 `(nil, nil, ErrDisabled)`；
  补文档写明 ctx 当前未使用、清理函数由调用方持有（InitDB 自身不注册）。
  影响面：把 `err != nil` 当作失败处理的调用方会从「拿到 nil DB」变成报错；
  `inject.InitInjector` 已显式忽略 `ErrDisabled`，行为不变（DB 为 nil）。
- **breaking** `dbx` 的 `Where` / `WhereId` / `WhereLike` / `WhereIn` / `NotDeleted` 改为返回
  `*gorm.DB`，调用方须改写成 `db = dbx.Where(db, ...)`。旧写法仍能编译，但 clone 链
  （`Session()` 之后或根 DB）上的条件会继续静默丢失。
- `logger` caller 抓取改为 `Info` 等方法现场抓栈，业务无需再配 `CallerSkip`。
- `server`：中间件改为全部读取 `config.C.Middleware.*` 配置（此前写死 `Default*Config`，
  配置段无人消费）；gin 模式跟随 `General.DebugMode`（此前写死 `DebugMode`）。
- `config`：`[Middleware.Logger]` 请求体 / 响应体阈值默认统一为 1MB（原为 4096 / 1024 两套）。
- **breaking** `logger.ConsoleSink.MinLevel` / `logger.FileSink.MinLevel` 由 `zapcore.Level`
  改为 `*zapcore.Level`（nil = 继承全局 level）。原因：`zapcore.Level` 的零值恰好是
  `InfoLevel`，用值无法区分「显式要求 Debug」与「未设置」，此前两种情况行为相同。
- `logger.Logger.Skip` 由「就地修改自身」改为「返回派生副本」，与 `With` 的派生语义一致，
  消除并发下的数据竞争。
- `logger.Sampling` 现在是「每秒同 msg 最多打印 N 条」（此前 thereafter=N，实际是每 N 条放 1 条）。

### Fixed
- `dbx`：`InitDB` 的 cleanup 判断写反，连接池从未关闭。
- `dbx`：`Trans.Exec` 在 `Trans.DB` 为 nil（`Enable=false` 没开库）时返回 `ErrDisabled`，
  不再 nil panic；`inject` 包补首个测试覆盖 `Enable=false` 的初始化路径。
- `dbx`：`Trans.Exec` 显式 `WithContext`，事务继承调用方 ctx（deadline / cancel 生效）；
  对应测试改为把 ctx 错误向上抛，让回滚语义可断言。
- `dbx`：`WhereLike` 改用 `like` 关键字（原先用 `=`），并补充跨方言大小写敏感性说明。
- `dbx`：`OrderByParams` 的标识符白名单会静默丢弃 `CASE ... END` 类表达式。
  影响面：依赖 `OrderFields` 传表达式的调用方（如 mogo admin 渠道列表的状态分层排序
  `enabled > auto_disabled > disabled`）会静默失效，结果顺序与预期相反。
  修法不是放宽白名单（那会重新打开注入面），而是新增 `RawOrderFields` 显式通道，
  并配 `DroppedFields()` 让丢弃可观测。
- `dbx`：`Where` 系列在 clone 链上静默丢失条件（gorm 在 `clone > 0` 时返回新实例）。
- `web`：`ResError` 用 `"%s"` 包住错误消息，避免消息里的 `%` 被 `Sprintf` 损坏成
  `%!s(MISSING)` 后既污染日志又返回客户端。
- `middleware`：Auth 放行 CORS 预检 `OPTIONS` 请求，避免预检被 401。
- `middleware`：Trace 出站回写 header 改用 `ResponseTraceKey`（原先读写都用 `RequestHeaderKey`）。
- `middleware`：访问日志改用 `c.Next()` 之后的 ctx，补回 `user_id`。
- `middleware`：`SkippedPathPrefixes` 对 `"/"` 改为精确匹配根路径，不再放行所有路径。
- `middleware`：日志默认值存在两套且不一致（`DefaultLoggerConfig` 1MB vs `LoggerWithConfig` 4096/1024），
  统一提为常量 1MB。
- `logger`：span 移除 `sync.Pool`，消除父 span 悬空指针与数据竞争。
- `logger`：`ConsoleEncoder` 的 `ObjectEncoder` 方法全部是 no-op，而 zap 的 `ioCore.With`
  走 `f.AddTo(clone.enc)`，导致 `logger.From(ctx)` 的 `trace_id` / `user_id` / `tag` / `span`
  与 `Logger.With(...)` 字段在 console 端全部丢失（JSON 端正常，两端不一致）；
  同时 `isFrameKey` 把 `trace_id` / `user_id` / `tag` / `cost_ms` 等当帧字段抑制，一并改正。
- `logger`：`InfoF` / `DebugF` / `WarnF` / `ErrorF` 不注入 caller，而访问日志、recovery、
  ginx 错误日志这些主要出口都走它们；默认配置下（`CallerSkip=0`）这些日志拿不到调用点位置。
- `logger`：`CallerSkip <= 0` 时不再抓 caller，消除 zap 的 `failed to get caller` 警告。
- `logger`：`command/start` 启动时把 `config.C.Logger` 透传给 `logger.InitWithConfig`，
  `[Logger.File].Enable = true` 此前不生效。
- `model`：`BaseModel` 的 `created_by` / `updated_by` / `deleted_by` 补 `size:64`。
- `config`：`CopyBody.MaxContentLen` 的 `default` 标签漏引号，32MB 默认值静默失效。
- `logger`：span 的 `Set` / `Err` / `End` 并发数据竞争（`fields` 与 `err` 无锁保护，
  且 `End` 边读边被写），现改为互斥量保护 + 快照读取。
- `logger`：span 结束日志改用带 ctx 字段的 logger（此前直接用 `zap.L()`，
  结束那一行缺 `trace_id` / `user_id` / `tag`，链路信息断掉）。
- `logger`：重复调用 `InitWithConfig` 不再泄漏上一轮的 lumberjack 文件句柄；
  返回的 cleanup 幂等，且先 flush 再关文件（此前顺序相反，flush 写向已关闭文件）。
- `logger`：cleanup 后全局 logger 仍指向已关闭的 sink；现在在全局 logger 确实是本轮
  安装的那个时才清空。
- `logger`：`Multi` 只有一个 sink 时仍返回 `multiCore`。此前直接返回裸 core，
  导致 `DisableSink` / `EnableSink` / `SinkCount` 全部失效。
- `logger`：`multiCore.With` 派生的 core 继承 `disabled` 状态，并与原 core 共享同一个开关
  （此前派生副本丢失 disabled，被关掉的 sink 会复活）。
- `logger`：console encoder 渲染 `error` 时前缀重复（`error=error=xxx`），
  `duration` 因载荷位置判断错误渲染成空值，`float32` 渲染成 `null`，
  `zap.Skip()` 字段被当成 kv 打印。
- `logger`：caller 帧匹配改用「目录比较」，此前用路径子串 `/logger/`，业务包名含 logger
  会被误判为框架帧而丢失调用点。
- `logger`：`argsToFields` 遇到非字符串 key 时会把它静默变成空字符串 key（值还在、键丢了），
  现改为用该值的字面量作为 key；奇数个参数时最后一个的语义改为 key（此前注释与实现不符）。
- `logger`：`SetGlobal(nil)` 现在真正清空全局 logger（此前是空操作，测试里的「还原」
  还原不掉）。
- `logger`：非法配置（level / console color / theme / stacktrace）现在启动即报错，
  不再静默按默认值跑。
- `logger`：JSON encoder 补上 caller 字段（此前 `CallerKey` 未设置，文件侧日志一直缺调用点位置），
  且仅在开启 `WithCaller` 时输出。
- `logger`：caller 输出保留「目录/文件名」两段（此前只剩文件名）。
- `logger`：删除死代码——未被引用的 `newJSONCore` / `newFileCore` / `nopCore`，
  以及 `multiCore` 里从未被读取的 `minLevel` 与 `coreMinLevel`。
- `logger`：console 的 `bright` 主题此前与 `default` 完全相同（配置项形同虚设）。
- `logger`：console encoder 的 `writeMessage` 注释与实现不符（注释说正文灰化，实际未灰化），
  已按实现修正注释。
- `middleware`：`AuthConfig.AllowedPathPrefixes` 此前在实现里被注释掉，配置写了也不生效；
  现在真正生效（非空时只对这些前缀下的路径做认证，其余路径直接放行且不调用 `Parse`），
  空串前缀视为未设置。
- `server`：仅在 `General.ContextPath` 非空时才下发 `AllowedPathPrefixes`
  （此前下发的空串会匹配所有路径）。

### Removed
- `CLAUDE.md` 项目文档。

## [0.1.5] - 2026-02-25

### Added
- 项目文档（CLAUDE.md）

### Changed
- 重构依赖注入为手动实现（移除 Wire 依赖）
- 升级 Go 版本至 1.26

### Fixed
- 完成默认 CRUD 功能，Model 配合修改

## [0.1.4] - 2023-09-27

### Added
- 错误处理模块

### Changed
- 将可复用的内容迁移到 mog
- 重构依赖注入为手动实现

### Fixed
- 完成默认 CRUD 功能，Model 配合修改

## [0.1.3] - 2023-09-27

### Added
- MinIO 客户端配置增加 UseSSL 选项

### Changed
- 更新 MinIO 客户端函数名称，客户端安全默认设为 false

### Fixed
- 修正 MinIO 工具命令问题

## [0.1.2] - 2023-09-22

### Added
- 配置支持扩展配置（ext config）

## [0.1.1] - 2023-09-12

### Added
- 数据库配置增加开关控制

## [0.1.0] - 2023-09-08

### Added
- 初始版本发布
- 基于 Gin 的 Web 框架
- GORM 数据库支持（MySQL、PostgreSQL、SQLite）
- JWT 认证中间件
- 配置管理（TOML 格式）
- 日志系统（基于 zap）
- 错误处理
- MinIO 对象存储支持
- 邮件发送功能
- 缓存支持（内存、Redis）
- 读写分离支持

---

[Unreleased]: https://github.com/puras/mog/compare/v0.1.6...HEAD
[0.1.6]: https://github.com/puras/mog/compare/v0.1.5...v0.1.6
[0.1.5]: https://github.com/puras/mog/compare/v0.1.4...v0.1.5
[0.1.4]: https://github.com/puras/mog/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/puras/mog/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/puras/mog/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/puras/mog/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/puras/mog/releases/tag/v0.1.0
