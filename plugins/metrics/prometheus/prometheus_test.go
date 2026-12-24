package prometheus

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/client"
	"github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/server"
)

type echoService struct{}

func (*echoService) Echo(_ *context.Context, value string) (string, error) {
	if value == "" {
		return "", errors.New("empty input")
	}
	return value, nil
}

func TestRPCMetrics(t *testing.T) {
	exp := NewServer("127.0.0.1:0").(*Exporter)
	defer exp.Close()
	other, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()

	addr := exerciseRPC(t, exp)
	body := scrape(t, exp)
	for _, want := range []string{
		`counter{addr="%s",service="Test.Echo",type="call_all"} 3`,
		`counter{addr="%s",service="Test.Echo",type="call_complete"} 1`,
		`counter{addr="%s",service="Test.Echo",type="call_failed"} 2`,
	} {
		line := fmt.Sprintf(want, addr) + "\n"
		if !strings.Contains(body, line) {
			t.Errorf("missing %q in metrics:\n%s", line, body)
		}
	}
	for _, kind := range []string{"recv", "send"} {
		prefix := fmt.Sprintf(`traffic{addr="%s",service="Test.Echo",type="%s"} `, addr, kind)
		if !strings.Contains(body, prefix) || strings.Contains(body, prefix+"0\n") {
			t.Errorf("missing positive %s traffic:\n%s", kind, body)
		}
	}
	if strings.Contains(scrape(t, other), "Test.Echo") {
		t.Error("exporters shared RPC counters")
	}
}

func scrape(t *testing.T, exp *Exporter) string {
	t.Helper()
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + exp.Addr().String() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("scrape: %s, %v, %s", resp.Status, err, body)
	}
	return string(body)
}

func exerciseRPC(t *testing.T, exp *Exporter) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	s := server.New(server.WithAddressServer(addr), server.WithPlugin(exp))
	if err := s.RegisterClass("Test", new(echoService), nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Service() }()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatalf("RPC server stopped during startup: %v", err)
		case <-deadline:
			t.Fatal("RPC server did not start")
		case <-time.After(10 * time.Millisecond):
		}
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			_ = conn.Close()
			break
		}
	}
	// Wait for AfterSend4S to finish before scraping the counters.
	defer func() {
		if err := s.Stop(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}()
	c, err := client.New(client.WithNsStorage(ns.NewFixedStorage([]string{addr})))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if reply, err := c.RawCall("Test.Echo", nil, ctx, [][]byte{[]byte(`"hello"`)}); err != nil || len(reply) != 1 || string(reply[0]) != `"hello"` {
		t.Fatalf("Echo: %v, %v", reply, err)
	}
	for _, input := range []string{`""`, `42`} {
		if _, err := c.RawCall("Test.Echo", nil, ctx, [][]byte{[]byte(input)}); err == nil {
			t.Fatalf("expected error for input %#v", input)
		}
	}
	return addr
}
