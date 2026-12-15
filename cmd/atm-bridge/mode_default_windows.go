//go:build !atm_canary

package main

import "github.com/yyxxd/agent-title-manager/internal/ipc"

var parseRequest = ipc.Parse

func bridgeScope() (string, error) {
	_, scope, err := ipc.Profile()
	return scope, err
}
