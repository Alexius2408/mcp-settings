package main

import (
	"net"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
	"tailscale.com/net/netmon"
)

// Android doesn't let normal apps list network interfaces the usual way
// (netlink: "netlinkrib: permission denied"). Termux's own Go has a patch for
// that, the official Go used by the GitHub build doesn't. So we ask the
// kernel with the old SIOCGIFCONF ioctl (allowed for apps) and give that list
// to Tailscale.
func init() {
	if _, err := net.Interfaces(); err == nil {
		return // the normal way works (e.g. Termux's Go): nothing to do
	}
	netmon.RegisterInterfaceGetter(ioctlInterfaces)
}

func ioctlInterfaces() ([]netmon.Interface, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)

	const ifreqSize = 40 // struct ifreq on 64-bit Linux
	buf := make([]byte, 64*ifreqSize)
	conf := struct {
		Len int32
		_   int32
		Buf uintptr
	}{Len: int32(len(buf)), Buf: uintptr(unsafe.Pointer(&buf[0]))}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.SIOCGIFCONF, uintptr(unsafe.Pointer(&conf))); errno != 0 {
		return nil, errno
	}

	var out []netmon.Interface
	for off := 0; off+ifreqSize <= int(conf.Len); off += ifreqSize {
		req := buf[off : off+ifreqSize]
		name := strings.TrimRight(string(req[:16]), "\x00")
		// sockaddr_in: family(2) port(2) addr(4)
		ip := net.IPv4(req[20], req[21], req[22], req[23])
		flags := net.FlagUp | net.FlagRunning | net.FlagMulticast
		if ip.IsLoopback() {
			flags = net.FlagUp | net.FlagRunning | net.FlagLoopback
		}
		ifc := &net.Interface{Index: len(out) + 1, MTU: 1500, Name: name, Flags: flags}
		out = append(out, netmon.Interface{Interface: ifc, AltAddrs: []net.Addr{&net.IPNet{IP: ip, Mask: net.CIDRMask(32, 32)}}})
	}
	return out, nil
}
