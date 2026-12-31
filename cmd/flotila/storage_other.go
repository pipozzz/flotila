//go:build !linux

package main

import (
	"context"
	"errors"
)

func storageNode(context.Context, string) error { return errors.New("shared storage runs on Linux") }
