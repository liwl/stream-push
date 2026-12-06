// Command stream-push-web runs the HTTP management console for RTSP stress tests.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"stream-push/internal/server"
	"stream-push/internal/task"
)

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	dataDir := flag.String("data", "data", "directory for task data and artifacts")
	source := flag.String("source", "assets/test.ts", "default H.264 MPEG-TS source file")
	flag.Parse()

	mgr, err := task.New(*dataDir, *source)
	if err != nil {
		log.Fatalf("init task manager: %v", err)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           server.New(mgr, *dataDir, *source).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("Web console listening on http://%s", *addr)
		log.Printf("Data directory: %s", *dataDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	fmt.Println("\nshutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}
