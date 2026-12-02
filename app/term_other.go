//go:build !linux && !android

package main

import "errors"

// echoOff is only needed in Termux (Android/Linux).
func echoOff(int) (func(), error) {
	return nil, errors.New("hidden input is only supported on Linux and Android")
}
