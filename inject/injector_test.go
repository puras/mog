package inject

import (
	"context"
	"errors"
	"testing"

	"github.com/puras/mog/config"
	"github.com/puras/mog/dbx"
)

// Enable=false 是合法配置：InitInjector 不应因 dbx.ErrDisabled 失败，
// 返回的 Injector 里 DB / Trans.DB 为 nil，cleanup 可正常调用。
func TestInitInjector_DatabaseDisabled(t *testing.T) {
	old := config.C.Storage.DataBase
	defer func() { config.C.Storage.DataBase = old }()
	config.C.Storage.DataBase.Enable = false

	inj, cleanup, err := InitInjector(context.Background())
	if err != nil {
		t.Fatalf("Enable=false 时 InitInjector 不应失败: %v", err)
	}
	if cleanup == nil {
		t.Fatal("cleanup 不应为 nil")
	}
	defer cleanup()
	if inj == nil {
		t.Fatal("Injector 不应为 nil")
	}
	if inj.DB != nil {
		t.Errorf("Enable=false 时 DB 应为 nil，实际 %v", inj.DB)
	}
	if inj.Trans == nil || inj.Trans.DB != nil {
		t.Errorf("Trans 应为非 nil 且 DB 为 nil，实际 %+v", inj.Trans)
	}
	if inj.Auth == nil {
		t.Error("Auth 不应为 nil")
	}

	// 没开库时误用事务要拿到可判定的错误，而不是 panic。
	reached := false
	err = inj.Trans.Exec(context.Background(), func(context.Context) error {
		reached = true
		return nil
	})
	if !errors.Is(err, dbx.ErrDisabled) {
		t.Fatalf("没开库时 Trans.Exec 应返回 ErrDisabled，实际 %v", err)
	}
	if reached {
		t.Error("没开库时不应进入事务回调")
	}
}
