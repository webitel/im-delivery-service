package web

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

var errPrivate = errors.New("push endpoint address is not public")

// publicDialer checks the resolved IP at connect time, which also covers DNS rebinding.
func publicDialer() *net.Dialer {
	return &net.Dialer{
		Timeout: requestTimeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			return checkPublic(address)
		},
	}
}

func checkPublic(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}

	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsUnspecified() || addr.IsMulticast() ||
		cgnat.Contains(addr) {
		return fmt.Errorf("%w: %s", errPrivate, addr)
	}

	return nil
}
