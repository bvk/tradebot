package analyticsapi

import (
	"errors"
	"fmt"
	"net"
	"strconv"
)

// ListenLoopback creates a TCP listener only for an explicit IP loopback
// address. It prevents the private analytics API from accidentally becoming a
// LAN or internet-facing listener.
func ListenLoopback(address string) (net.Listener, error) {
	if err := validateLoopbackAddress(address); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("listen for private analytics API: %w", err)
	}
	return listener, nil
}

func validateLoopbackAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" {
		return errors.New("analytics listener must be an IP loopback address with a port")
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return errors.New("analytics listener must use an explicit IP loopback address")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return errors.New("analytics listener port must be between 1 and 65535")
	}
	return nil
}
