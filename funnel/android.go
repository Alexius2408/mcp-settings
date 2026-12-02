package main

import (
	_ "tailscale.com/feature/androidbin" // network interfaces, DNS and certificates the Android way

	"tailscale.com/net/netns"
)

// On normal Linux, Tailscale marks or binds its own sockets to a network
// interface. An Android app isn't allowed to do that, and the connections
// then just hang. Plain sockets work fine here.
func init() {
	netns.SetEnabled(false)
}
