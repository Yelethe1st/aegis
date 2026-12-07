// hello is the sample tenant service. It serves a greeting on / and, for
// canary analysis, a Prometheus counter of the requests it has answered on
// /metrics, using only the standard library so the image stays a single
// static binary.
package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// fault is set at build time (the Dockerfile's FAULT build argument) to
// produce a deliberately broken release for the canary-abort exercise: every
// greeting fails with 500. Release builds leave it empty.
var fault string

// version, set at build time (the Dockerfile's VERSION build argument), is
// reported in the Aegis-Sample-Version header when it is not empty.
var version string

// requests counts answered greetings by HTTP status code.
type requests struct {
	mu     sync.Mutex
	byCode map[int]uint64
}

func (r *requests) inc(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byCode[code]++
}

// ServeHTTP writes the counter in the Prometheus text exposition format,
// under the conventional name and code label (as promhttp's instrumentation
// uses) that the platform's canary analysis queries.
func (r *requests) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	r.mu.Lock()
	codes := make([]int, 0, len(r.byCode))
	for code := range r.byCode {
		codes = append(codes, code)
	}
	sort.Ints(codes)
	counts := make([]uint64, len(codes))
	for i, code := range codes {
		counts[i] = r.byCode[code]
	}
	r.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintln(w, "# HELP http_requests_total Greetings answered, by HTTP status code.")
	fmt.Fprintln(w, "# TYPE http_requests_total counter")
	for i, code := range codes {
		fmt.Fprintf(w, "http_requests_total{code=%q} %d\n", strconv.Itoa(code), counts[i])
	}
}

func main() {
	// "hello digest FILE" prints the file's SHA-256, so the secrets exercise
	// can check a mounted secret through kubectl exec without printing it
	// (the image has no shell or coreutils).
	if len(os.Args) == 3 && os.Args[1] == "digest" {
		data, err := os.ReadFile(os.Args[2])
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%x\n", sha256.Sum256(data))
		return
	}
	// Both codes appear from the start, so a rate over them is 0 rather than
	// missing before the first request of each kind.
	counter := &requests{byCode: map[int]uint64{http.StatusOK: 0, http.StatusInternalServerError: 0}}
	mux := http.NewServeMux()
	mux.Handle("/metrics", counter)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if version != "" {
			w.Header().Set("Aegis-Sample-Version", version)
		}
		if fault != "" {
			counter.inc(http.StatusInternalServerError)
			http.Error(w, "injected fault", http.StatusInternalServerError)
			return
		}
		counter.inc(http.StatusOK)
		fmt.Fprintln(w, "Hello from Aegis")
	})
	s := &http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	// On SIGTERM, stop accepting connections and let requests in flight
	// finish. Aegis's preStop sleep has already taken the Pod out of the
	// Service endpoints by then.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := s.Shutdown(shutdown); err != nil {
			log.Print(err)
		}
	}()
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	// ListenAndServe returns as soon as Shutdown starts; wait for the drain.
	<-drained
}
