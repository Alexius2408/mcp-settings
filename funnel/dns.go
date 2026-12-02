package main

import (
	"context"
	"net"
	"os"
	"time"
)

// Go's own DNS lookup reads /etc/resolv.conf, which Android doesn't have.
// Tailscale's androiddns support fixes that when Android's DNS socket is
// reachable; if it isn't, ask public DNS servers instead, so the funnel can
// still find Tailscale's servers.
func init() {
	if _, err := os.Stat("/etc/resolv.conf"); err == nil || net.DefaultResolver.Dial != nil {
		return
	}
	servers := []string{"1.1.1.1:53", "8.8.8.8:53", "9.9.9.9:53"}
	net.DefaultResolver.PreferGo = true
	net.DefaultResolver.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 3 * time.Second}
		var last error
		for _, s := range servers {
			c, err := d.DialContext(ctx, network, s)
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}
}
