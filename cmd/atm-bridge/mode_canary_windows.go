//go:build atm_canary

package main

import (
	"os"

	"github.com/yyxxd/agent-title-manager/internal/canary"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
)

var parseRequest = ipc.ParseCanary

func bridgeScope() (string, error) {
	cfg, err := canary.Load(os.Getenv("ATM_CANARY_CONFIG"))
	if err != nil {
		return "", err
	}
	return cfg.Scope(os.Getenv("ATM_CANARY_PIPE"))
}
