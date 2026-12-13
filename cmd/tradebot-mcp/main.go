// tradebot-mcp serves the read-only Tradebot analytics MCP over stdio.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/bvk/tradebot/analyticsapi"
	"github.com/bvk/tradebot/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const version = "0.1.0"

func main() {
	log.SetFlags(0)
	log.SetPrefix("tradebot-mcp: ")
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: tradebot-mcp <serve|init-token> [options]")
		os.Exit(2)
	}
	if os.Args[1] == "init-token" {
		initToken(os.Args[2:])
		return
	}
	if os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: tradebot-mcp <serve|init-token> [options]")
		os.Exit(2)
	}
	fset := flag.NewFlagSet("serve", flag.ContinueOnError)
	fset.SetOutput(os.Stderr)
	endpoint := fset.String("endpoint", os.Getenv("TRADEBOT_ANALYTICS_ENDPOINT"), "private Tradebot analytics endpoint")
	tokenFile := fset.String("token-file", os.Getenv("TRADEBOT_ANALYTICS_TOKEN_FILE"), "owner-only analytics bearer-token file")
	if err := fset.Parse(os.Args[2:]); err != nil {
		os.Exit(2)
	}
	client, err := analyticsapi.NewClientFromTokenFile(*endpoint, *tokenFile)
	if err != nil {
		log.Fatal(err)
	}
	server := mcpserver.New(client, version)
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func initToken(args []string) {
	fset := flag.NewFlagSet("init-token", flag.ContinueOnError)
	fset.SetOutput(os.Stderr)
	tokenFile := fset.String("token-file", os.Getenv("TRADEBOT_ANALYTICS_TOKEN_FILE"), "new owner-only analytics bearer-token file")
	if err := fset.Parse(args); err != nil {
		os.Exit(2)
	}
	if err := analyticsapi.CreateTokenFile(*tokenFile); err != nil {
		log.Fatal(err)
	}
	fmt.Fprintln(os.Stderr, "analytics token file created")
}
