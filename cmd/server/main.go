package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go-build-database/internal/db"
)

func main() {
	var (
		addr    = flag.String("addr", ":8080", "HTTP listen address (e.g., :8080 or 127.0.0.1:8080)")
		dataDir = flag.String("data-dir", "./data", "directory for WAL and snapshot files")
	)
	flag.Parse()

	eng, err := db.Open(*dataDir)
	if err != nil {
		log.Fatalf("open database %s: %v", *dataDir, err)
	}
	defer func() {
		if err := eng.Close(); err != nil {
			log.Printf("close database warning: %v", err)
		}
	}()

	sum := eng.Summary()
	log.Printf("loaded %d transactions from %s (net=%d)", sum.TransactionCount, *dataDir, sum.NetTotal)

	srv := NewServer(eng)
	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("listening on %s (GET /v1/transactions, GET /v1/transactions.csv, GET /health)", *addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("shutting down HTTP server...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("graceful shutdown error: %v", err)
	}
}
