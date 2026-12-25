package command

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/puras/mog/config"
	"github.com/puras/mog/logger"
	"github.com/puras/mog/server"
	"github.com/urfave/cli/v2"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func StartCmd(params server.ServerParam) *cli.Command {
	return &cli.Command{
		Name:  "start",
		Usage: "Start Server",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "conf",
				Aliases: []string{"c"},
				Usage:   "Configuration file",
				Value:   "conf/config.toml",
			},
			&cli.BoolFlag{
				Name:    "daemon",
				Aliases: []string{"d"},
				Usage:   "Run as a daemon",
			},
		},
		Action: func(c *cli.Context) error {
			defer func() {
				_ = zap.L().Sync()
			}()
			ctx := logger.NewTag(context.Background(), logger.TagKeyMain)
			return server.Run(ctx, func(ctx context.Context) (func(), error) {
				confFile := c.String("conf")
				daemon := c.Bool("daemon")

				if daemon {
					bin, err := filepath.Abs(os.Args[0])
					if err != nil {
						logger.From(ctx).Error("Failed to get absolute path for command", zap.Error(err))
						return nil, err
					}
					command := exec.Command(bin, "start", "--conf", confFile)
					err = command.Start()
					if err != nil {
						logger.From(ctx).Error("Failed to start daemon thread", zap.Error(err))
						return nil, err
					}
					_ = os.WriteFile(fmt.Sprintf("%s.lock", c.App.Name), []byte(fmt.Sprintf("%d", command.Process.Pid)), 0666)
					os.Exit(0)
				}

				config.MustLoad(confFile)
				if config.C.IsDebug() {
					config.C.Print()
				}
				loggerClean, err := initLoggerFromConfig(config.C.Logger)
				if err != nil {
					return nil, err
				}
				logger.From(ctx).Info("Starting server",
					zap.String("config file", confFile),
					zap.Bool("daemon", daemon),
					zap.Int("pid", os.Getpid()),
				)

				if err := params.Init(ctx); err != nil {
					return nil, err
				}

				startClean, err := server.Start(ctx, params.GetInjector(ctx), params.RegistryRoutes, params.ParseCurrentUser)
				if err != nil {
					return nil, err
				}

				return func() {
					if startClean != nil {
						startClean()
					}
					if loggerClean != nil {
						loggerClean()
					}
				}, nil
			})
		},
	}
}

// initLoggerFromConfig 把 config.Config 内的 Logger 段翻译成 logger.Config 并调用 Init。
// 单一函数集中处理：console / file / sampling 字段映射 + 字符串 level 解析。
func initLoggerFromConfig(c config.Logger) (func(), error) {
	lvl, err := logger.ParseLevel(c.Level)
	if err != nil {
		lvl = zapcore.InfoLevel
	}
	consoleLevel, err := parseOptionalLevel(c.Console.Level)
	if err != nil {
		return nil, err
	}
	fileLevel, err := parseOptionalLevel(c.File.Level)
	if err != nil {
		return nil, err
	}
	return logger.InitWithConfig(logger.Config{
		Level:      lvl,
		CallerSkip: c.CallerSkip,
		Sampling:   c.Sampling,
		Stacktrace: c.Stacktrace,
		Console: logger.ConsoleSink{
			Enable:     c.Console.Enable,
			Color:      defaultIfEmpty(c.Console.Color, "auto"),
			Theme:      defaultIfEmpty(c.Console.Theme, "default"),
			TimeLayout: defaultIfEmpty(c.Console.TimeLayout, "15:04:05.000"),
			MinLevel:   consoleLevel,
		},
		File: logger.FileSink{
			Enable:     c.File.Enable,
			Path:       c.File.Path,
			MaxSize:    c.File.MaxSize,
			MaxBackups: c.File.MaxBackups,
			MaxAge:     c.File.MaxAge,
			Compress:   c.File.Compress,
			LocalTime:  c.File.LocalTime,
			MinLevel:   fileLevel,
		},
	})
}

// parseOptionalLevel 解析可选的 sink 级别；空字符串返回 nil（表示继承全局级别）。
func parseOptionalLevel(s string) (*zapcore.Level, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	lvl, err := logger.ParseLevel(s)
	if err != nil {
		return nil, err
	}
	return &lvl, nil
}

func defaultIfEmpty(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
