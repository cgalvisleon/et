package server

import (
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// freePort: un puerto TCP libre en localhost
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// TestStartRunsOnClose: una señal de apagado hace que Start corra los OnStop con el HTTP atendiendo, lo detenga, corra
// los OnClose una vez y vuelva.
func TestStartRunsOnClose(t *testing.T) {
	port := freePort(t)
	srv := New("test", port)
	srv.Get("/ping", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("pong")) })
	var closed atomic.Int32
	srv.OnClose(func() { closed.Add(1) })
	url := fmt.Sprintf("http://127.0.0.1:%d/ping", port)
	var stopped atomic.Int32
	srv.OnStop(func() {
		stopped.Add(1)
		if closed.Load() != 0 {
			t.Error("OnClose corrió antes que OnStop")
		}
		resp, err := http.Get(url)
		if err != nil {
			t.Errorf("el HTTP ya no atendía durante OnStop: %v", err)
			return
		}
		resp.Body.Close()
	})

	done := make(chan struct{})
	go func() {
		srv.Start()
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("el servidor no respondió: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	srv.stop <- syscall.SIGTERM
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Start no volvió después de la señal")
	}

	if stopped.Load() != 1 || closed.Load() != 1 {
		t.Fatalf("OnStop corrió %d veces y OnClose %d", stopped.Load(), closed.Load())
	}
	if _, err := http.Get(url); err == nil {
		t.Fatal("el HTTP sigue atendiendo después de Close")
	}

	srv.Close()
	if stopped.Load() != 1 || closed.Load() != 1 {
		t.Fatalf("un segundo Close repitió los hooks: OnStop %d, OnClose %d", stopped.Load(), closed.Load())
	}
}
