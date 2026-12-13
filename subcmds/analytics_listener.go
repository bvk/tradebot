package subcmds

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/bvk/tradebot/analyticsapi"
)

// startPrivateAnalytics starts the opt-in private API in the Tradebot process.
// The MCP can only reach this API over a separate loopback listener; datastore
// access remains owned by this process.
func startPrivateAnalytics(ctx context.Context, address, tokenFile string, provider analyticsapi.Provider) (*http.Server, error) {
	if address == "" && tokenFile == "" {
		return nil, nil
	}
	if address == "" || tokenFile == "" {
		return nil, errors.New("analytics-listen and analytics-token-file must be supplied together")
	}
	handler, err := analyticsapi.NewHandlerFromTokenFile(tokenFile, provider)
	if err != nil {
		return nil, fmt.Errorf("create private analytics API: %w", err)
	}
	listener, err := analyticsapi.ListenLoopback(address)
	if err != nil {
		return nil, err
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("private analytics API stopped", "error", err)
		}
	}()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	slog.Info("private analytics API started", "address", listener.Addr().String())
	return server, nil
}
