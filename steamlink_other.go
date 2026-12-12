//go:build !windows

package main

import "errors"

func openLink(string) error { return errors.New("Steam links are only opened on Windows") }
