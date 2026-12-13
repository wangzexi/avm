//go:build !with_tailscale

package main

import (
	"context"
	"errors"
)

func startTailnet(context.Context, *Gateway, string, string, bool) (tailnetRuntimeNode, error) {
	return nil, errors.New("gateway built without Tailscale")
}
