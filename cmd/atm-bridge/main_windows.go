package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/yyxxd/agent-title-manager/internal/canary"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
)

func main() {
	if err := json.NewEncoder(os.Stdout).Encode(run()); err != nil {
		os.Exit(1)
	}
}

func run() ipc.Response {
	if len(os.Args) != 2 || os.Args[1] != "rpc" {
		return ipc.Failure(errors.New("用法: atm-bridge.exe rpc"))
	}
	parse := ipc.Parse
	if canary.Build {
		parse = ipc.ParseCanary
	}
	request, err := parse(os.Stdin)
	if err != nil {
		return ipc.Failure(err)
	}
	_, scope, err := ipc.Profile()
	if err != nil {
		return ipc.Failure(err)
	}
	if canary.Build {
		config, err := canary.Load(os.Getenv("ATM_CANARY_CONFIG"))
		if err != nil {
			return ipc.Failure(err)
		}
		scope, err = config.Scope(os.Getenv("ATM_CANARY_PIPE"))
		if err != nil {
			return ipc.Failure(err)
		}
	}
	response, err := ipc.Call(context.Background(), scope, request)
	if err != nil {
		return ipc.Failure(err)
	}
	return response
}
