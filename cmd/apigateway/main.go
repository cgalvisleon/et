package main

import (
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/ettp/v2"
	"github.com/cgalvisleon/et/event"
	"github.com/cgalvisleon/et/logs"
)

/**
* main: The apigateway of et (ettp/v2): the routes arrive over NATS (NATS_HOST, required: without it the gateway
* stops at Start) and are kept in Redis (REDIS_HOST) or, without it, in ./apigateway.json; port, RPC port and parent
* by flag or variable (-port/GATEWAY_PORT 4040, -rpc_port/GATEWAY_RPC_PORT 4400, -parent/GATEWAY_PARENT /api)
**/
func main() {
	port := envar.SetIntByArg("-port", "GATEWAY_PORT", envar.GetInt("GATEWAY_PORT", 4040))
	rpc := envar.SetIntByArg("-rpc_port", "GATEWAY_RPC_PORT", envar.GetInt("GATEWAY_RPC_PORT", 4400))
	parent := envar.SetStrByArg("-parent", "GATEWAY_PARENT", envar.GetStr("GATEWAY_PARENT", "/api"))
	timeout := envar.GetFloat("TIMEOUT", 100)

	if envar.GetStr("REDIS_HOST", "") != "" {
		if err := cache.Load(); err != nil {
			logs.Panic(err)
		}
	}
	if err := event.Load(); err != nil {
		logs.Panic(err)
	}

	srv, err := ettp.New("Apigateway", &ettp.Config{
		Port:         port,
		RpcPort:      rpc,
		Parent:       parent,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  10 * time.Second,
		Timeout:      time.Duration(timeout) * time.Second,
		IsTLS:        false,
		CertFile:     "",
		KeyFile:      "",
		Debug:        true,
	})

	if err != nil {
		logs.Panic(err)
	}

	srv.Start()
}
