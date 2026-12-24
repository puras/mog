package inject

import (
	"context"
	"errors"

	"github.com/puras/mog/dbx"
	"github.com/puras/mog/jwtx"
	"gorm.io/gorm"
)

// Injector 依赖注入器
type Injector struct {
	DB    *gorm.DB
	Auth  jwtx.Auth
	Trans *dbx.Trans
}

// InitInjector 初始化注入器（手动依赖注入）
// 返回 Injector 实例和清理函数
func InitInjector(ctx context.Context) (*Injector, func(), error) {
	var cleanFns []func()

	// 1. 初始化数据库
	// Enable=false 是合法配置（不开库）：InitInjector 保持旧语义，DB 为 nil；
	// 需要数据库的调用方自己判 injector.DB == nil。
	db, dbClean, err := dbx.InitDB(ctx)
	if err != nil && !errors.Is(err, dbx.ErrDisabled) {
		return nil, nil, err
	}
	if dbClean != nil {
		cleanFns = append(cleanFns, dbClean)
	}

	// 2. 初始化JWT认证
	auth, authClean, err := jwtx.InitAuth(ctx)
	if err != nil {
		// 清理已初始化的资源
		for _, fn := range cleanFns {
			fn()
		}
		return nil, nil, err
	}
	if authClean != nil {
		cleanFns = append(cleanFns, authClean)
	}

	// 3. 构造注入器
	trans := &dbx.Trans{DB: db}
	injector := &Injector{
		DB:    db,
		Auth:  auth,
		Trans: trans,
	}

	// 4. 返回清理函数（逆序执行）
	return injector, func() {
		for i := len(cleanFns) - 1; i >= 0; i-- {
			cleanFns[i]()
		}
	}, nil
}
