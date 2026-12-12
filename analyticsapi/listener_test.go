package analyticsapi

import "testing"

func TestListenLoopbackRejectsUnsafeAddresses(t *testing.T) {
	for _, address := range []string{
		"", "localhost:10001", "0.0.0.0:10001", "192.0.2.1:10001", "127.0.0.1:0", "127.0.0.1:not-a-port",
	} {
		err := validateLoopbackAddress(address)
		if err == nil {
			t.Errorf("validateLoopbackAddress(%q) succeeded", address)
		}
	}
}

func TestListenLoopbackAcceptsIPv4AndIPv6(t *testing.T) {
	for _, address := range []string{"127.0.0.1:19001", "[::1]:19002"} {
		err := validateLoopbackAddress(address)
		if err != nil {
			t.Errorf("validateLoopbackAddress(%q): %v", address, err)
		}
	}
}
