// probe is a disposable integration-test client, and the lab's stand-in
// alert receiver, never part of a tenant workload.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func run(args []string) error {
	if len(args) == 1 && args[0] == "hold" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		<-ctx.Done()
		return nil
	}
	if len(args) == 2 && args[0] == "sink" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		return sink(ctx, args[1])
	}
	if len(args) == 3 && args[0] == "load" {
		perSecond, err := strconv.Atoi(args[2])
		if err != nil || perSecond < 1 || perSecond > 1000 {
			return fmt.Errorf("load rate must be 1 to 1000 requests per second")
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		load(ctx, args[1], perSecond)
		return nil
	}
	if len(args) == 2 && args[0] == "complete" {
		return complete(args[1])
	}
	if len(args) != 2 {
		return fmt.Errorf("usage: probe {allow|deny|dns-udp|dns-tcp} TARGET | probe tcp HOST:PORT | probe load TARGET [PER_SECOND] | probe sink ADDRESS | probe complete MODEL_URL")
	}
	mode, target := args[0], args[1]
	if mode == "load" {
		return run([]string{"load", target, "20"})
	}
	if mode == "tcp" {
		// A TCP connection is enough to show the network allows it; the
		// service behind it does its own authentication.
		conn, err := net.DialTimeout("tcp", target, 3*time.Second)
		if err != nil {
			return err
		}
		conn.Close()
		fmt.Printf("PASS connected %s\n", target)
		return nil
	}
	if mode == "dns-udp" || mode == "dns-tcp" {
		network := "udp"
		if mode == "dns-tcp" {
			network = "tcp"
		}
		resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _ string, address string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, address)
		}}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		ips, err := resolver.LookupHost(ctx, target)
		if err != nil {
			return err
		}
		if len(ips) == 0 {
			return fmt.Errorf("no DNS answers")
		}
		fmt.Printf("PASS %s %s\n", mode, target)
		return nil
	}
	if mode != "allow" && mode != "deny" {
		return fmt.Errorf("unknown mode %q", mode)
	}
	c := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	response, err := c.Get(target)
	if mode == "deny" {
		if response != nil {
			response.Body.Close()
			return fmt.Errorf("unexpected response %s", response.Status)
		}
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) {
			return fmt.Errorf("DNS failure is not proof of isolation: %w", err)
		}
		var netErr net.Error
		if err != nil && errors.As(err, &netErr) && netErr.Timeout() {
			fmt.Printf("PASS blocked %s\n", target)
			return nil
		}
		return fmt.Errorf("expected network timeout, got %v", err)
	}
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1024))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK || string(body) != "Hello from Aegis\n" {
		return fmt.Errorf("unexpected HTTP response %s %q", response.Status, body)
	}
	fmt.Printf("PASS reachable %s\n", target)
	return nil
}

// complete asks a model deployment's OpenAI-compatible API (ADR 0024) for a
// short chat completion and checks that it generated text.
func complete(base string) error {
	request, err := json.Marshal(map[string]any{
		"messages":   []map[string]string{{"role": "user", "content": "Name one colour."}},
		"max_tokens": 16,
	})
	if err != nil {
		return err
	}
	c := http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	response, err := c.Post(strings.TrimSuffix(base, "/")+"/v1/chat/completions", "application/json", strings.NewReader(string(request)))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var reply struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP response %s", response.Status)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&reply); err != nil {
		return err
	}
	if len(reply.Choices) == 0 || strings.TrimSpace(reply.Choices[0].Message.Content) == "" || reply.Usage.CompletionTokens == 0 {
		return fmt.Errorf("the model generated no text")
	}
	fmt.Printf("PASS completed %s tokens=%d\n", base, reply.Usage.CompletionTokens)
	return nil
}

// load sends perSecond requests a second to target until ctx ends, printing
// cumulative counts once a second as "ok=N failed=M versions=A:n,B:m":
// failed counts both error statuses and requests that got no response, and
// versions counts the successful responses by their Aegis-Sample-Version
// header (empty when none had one). The canary exercise
// reads these lines to measure what callers saw.
func load(ctx context.Context, target string, perSecond int) {
	c := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	var ok, failed uint64
	versions := map[string]uint64{}
	emit := func() {
		names := make([]string, 0, len(versions))
		for v := range versions {
			names = append(names, v)
		}
		sort.Strings(names)
		counts := make([]string, len(names))
		for i, v := range names {
			counts[i] = fmt.Sprintf("%s:%d", v, versions[v])
		}
		fmt.Printf("ok=%d failed=%d versions=%s\n", ok, failed, strings.Join(counts, ","))
	}
	request := time.NewTicker(time.Second / time.Duration(perSecond))
	defer request.Stop()
	report := time.NewTicker(time.Second)
	defer report.Stop()
	for {
		select {
		case <-ctx.Done():
			emit()
			return
		case <-report.C:
			emit()
		case <-request.C:
			response, err := c.Get(target)
			if err != nil {
				failed++
				continue
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				ok++
				if v := response.Header.Get("Aegis-Sample-Version"); v != "" {
					versions[v]++
				}
			} else {
				failed++
			}
		}
	}
}

// notification is what the sink keeps of each alert in an Alertmanager
// webhook: its labels and whether it was firing or resolved.
type notification struct {
	Status string            `json:"status"`
	Labels map[string]string `json:"labels"`
}

// sink serves as the lab's alert receivers: every receiver posts its
// Alertmanager webhooks to /<receiver>, and GET /<receiver> lists the alerts
// that receiver was sent, in order. It keeps them in memory only, so a
// restart forgets them, and keeps at most 1000 per receiver.
func sink(ctx context.Context, address string) error {
	var mu sync.Mutex
	received := map[string][]notification{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /{receiver}", func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			Alerts []notification `json:"alerts"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&msg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		kept := append(received[r.PathValue("receiver")], msg.Alerts...)
		if len(kept) > 1000 {
			kept = kept[len(kept)-1000:]
		}
		received[r.PathValue("receiver")] = kept
	})
	mux.HandleFunc("GET /{receiver}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		list := append([]notification{}, received[r.PathValue("receiver")]...)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(list)
	})
	server := &http.Server{Addr: address, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
