package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"nexodesk/internal/server"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "loopback HTTP listen address (put HTTPS reverse proxy in front)")
	data := flag.String("data", "data/server", "private persistent directory")
	origin := flag.String("origin", "", "public origin, for example https://desk.example.com")
	dev := flag.Bool("dev", false, "local HTTP development only")
	trustProxy := flag.Bool("trust-proxy", false, "trust a single X-Real-IP overwritten by a loopback reverse proxy")
	flag.Parse()
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("API must listen on a literal loopback IP")
	}
	if *dev && *origin == "" {
		*origin = "http://" + *listen
	}
	s, err := server.New(server.Config{DataDir: *data, Origin: *origin, Dev: *dev, TrustProxy: *trustProxy, InitialPassword: os.Getenv("NEXODESK_ADMIN_PASSWORD")})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	os.Unsetenv("NEXODESK_ADMIN_PASSWORD")
	h := &http.Server{Addr: *listen, Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		deadline, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = h.Shutdown(deadline)
	}()
	log.Printf("NexoDesk listening on %s (origin %s)", *listen, *origin)
	if err = h.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
