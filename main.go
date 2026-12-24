package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// main [Private]: starts the server and stops it cleanly.
func main() {
	if err := loadDotEnv(".env"); err != nil {
		log.Fatalf("read .env: %v", err)
	}
	app, err := newApp()
	if err != nil {
		log.Fatal(err)
	}
	if len(os.Args) > 1 && os.Args[1] == "seed" {
		if err := errors.Join(app.seed(context.Background()), app.close(context.Background())); err != nil {
			log.Fatal(err)
		}
		return
	}
	listen := envOr("LISTEN", "127.0.0.1:8080")
	server := &http.Server{Addr: listen, Handler: app.router, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	stopped, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	log.Printf("listening on %s", listen)
	select {
	case err = <-failed:
	case <-stopped.Done():
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	if err = errors.Join(err, server.Shutdown(ctx), app.close(ctx)); err != nil {
		log.Fatal(err)
	}
}

// envOr [Private]: reads a variable, or returns the default.
func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

// envList [Private]: reads a comma-separated variable.
func envList(name string) []string {
	return strings.FieldsFunc(os.Getenv(name), func(r rune) bool { return r == ',' || r == ' ' })
}
