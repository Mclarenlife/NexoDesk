package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"nexodesk/internal/agent"
)

func main() {
	var config agent.Config
	flag.StringVar(&config.Server, "server", "", "management HTTPS origin, e.g. https://panel.example.com")
	flag.StringVar(&config.DataDir, "data", "agent-data", "private persistent device credentials and replay ledger")
	flag.StringVar(&config.EnrollTokenFile, "enroll-token-file", "", "one-use enrollment token file, needed on first start only")
	flag.StringVar(&config.Name, "name", "", "friendly device name (default: hostname)")
	flag.StringVar(&config.RustDeskID, "rustdesk-id", "", "RustDesk ID to display in the management panel")
	flag.BoolVar(&config.Dev, "dev", false, "allow HTTP only for a loopback server during development")
	flag.BoolVar(&config.EnablePower, "enable-power", false, "allow immediate real shutdown/restart (default is dry run)")
	flag.Parse()
	a, err := agent.New(config)
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := a.Run(ctx); err != nil {
		log.Fatal(err)
	}
}
