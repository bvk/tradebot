package subcmds

import (
	"context"
	"testing"
)

func TestPrivateAnalyticsRequiresPairedConfiguration(t *testing.T) {
	server, err := startPrivateAnalytics(context.Background(), "", "", nil)
	if err != nil || server != nil {
		t.Fatalf("disabled private analytics = (%v, %v), want (nil, nil)", server, err)
	}
	for _, config := range []struct{ address, token string }{
		{"127.0.0.1:10001", ""},
		{"", "token-file"},
	} {
		server, err := startPrivateAnalytics(context.Background(), config.address, config.token, nil)
		if err == nil || server != nil {
			t.Errorf("startPrivateAnalytics(%q, %q) = (%v, %v), want configuration error", config.address, config.token, server, err)
		}
	}
}
