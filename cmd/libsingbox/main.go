package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"context"
	stdjson "encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/experimental/deprecated"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	E "github.com/sagernet/sing/common/exceptions"
	"github.com/sagernet/sing/common/json"
	"github.com/sagernet/sing/service"
)

type startPayload struct {
	Config       string `json:"config"`
	WorkingDir   string `json:"workingDir"`
	DisableColor bool   `json:"disableColor"`
}

var (
	instance   *box.Box
	instanceMu sync.Mutex
	cancelFunc context.CancelFunc
)

//export StartSingBox
//
// 启动 sing-box 实例并阻塞运行，直到 StopSingBox 被调用或 sing-box 自行退出。
// Java 侧通过 JNA 在独立线程中调用此函数，期望它是阻塞的。
func StartSingBox(payloadJSON *C.char) C.int {
	payloadStr := C.GoString(payloadJSON)

	// payload 是简单结构，用标准 json 即可
	var payload startPayload
	if err := stdjson.Unmarshal([]byte(payloadStr), &payload); err != nil {
		println("FATAL[0000] create service: parse payload: ", err.Error())
		return 1
	}

	if payload.WorkingDir != "" {
		if err := os.Chdir(payload.WorkingDir); err != nil {
			println("FATAL[0000] create service: chdir: ", err.Error())
			return 1
		}
	}

	configPath := payload.Config
	if configPath == "" {
		println("FATAL[0000] create service: config path is empty")
		return 1
	}

	if !filepath.IsAbs(configPath) {
		cwd, _ := os.Getwd()
		configPath = filepath.Join(cwd, configPath)
	}

	configContent, err := os.ReadFile(configPath)
	if err != nil {
		println("FATAL[0000] create service: read config: ", err.Error())
		return 1
	}

	// 按官方 sing-box cmd.go 的方式构建 context：
	// 1. service.ContextWith 注册 deprecated manager（处理废弃字段警告）
	// 2. include.Context 注册所有协议处理器（VMess/VLESS/Hysteria2/TUIC/SOCKS5/AnyTLS 等）
	ctx := context.Background()
	ctx = service.ContextWith(ctx, deprecated.NewStderrManager(log.StdLogger()))
	ctx = include.Context(ctx)

	// sing-box 的 option.Options 实现了 UnmarshalJSONContext，
	// 必须用 sing 的 json.UnmarshalContext，标准 encoding/json 无法正确解析
	var options option.Options
	if err = json.UnmarshalContext(ctx, configContent, &options); err != nil {
		println("FATAL[0000] create service: parse config: ", E.Cause(err, "decode config at ", configPath).Error())
		return 1
	}

	if payload.DisableColor {
		if options.Log == nil {
			options.Log = &option.LogOptions{}
		}
		options.Log.DisableColor = true
	}

	ctx, cancel := context.WithCancel(ctx)

	instanceMu.Lock()
	cancelFunc = cancel
	instanceMu.Unlock()

	instance, err = box.New(box.Options{
		Options: options,
		Context: ctx,
	})
	if err != nil {
		cancel()
		println("FATAL[0000] create service: ", E.Cause(err, "create service").Error())
		return 1
	}

	if err = instance.Start(); err != nil {
		cancel()
		instance.Close()
		instance = nil
		println("FATAL[0000] start service: ", E.Cause(err, "start service").Error())
		return 1
	}

	// 阻塞运行，直到 StopSingBox 取消 context
	// 官方 sing-box run 命令通过 OS signal 停止，这里由 Java 侧调用 StopSingBox 触发
	<-ctx.Done()

	instanceMu.Lock()
	instance.Close()
	instance = nil
	cancelFunc = nil
	instanceMu.Unlock()

	return 0
}

//export StopSingBox
func StopSingBox(_ *C.char) C.int {
	instanceMu.Lock()
	defer instanceMu.Unlock()

	if cancelFunc != nil {
		cancelFunc()
		cancelFunc = nil
	}
	return 0
}

func main() {
	panic("libsingbox is a shared library, not an executable")
}
