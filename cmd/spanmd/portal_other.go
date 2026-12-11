//go:build !linux

package main

import "context"

func probeNativeFileDialog(context.Context) error {
	return nil
}
