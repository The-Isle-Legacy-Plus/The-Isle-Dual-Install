//go:build !windows

package main

import "errors"

func copyToClipboard(string) error { return errors.New("copying is only available on Windows") }
