package server_test

import (
	"net"
	"ramdb/server"
	"testing"
	"time"
)

type ResponseCompatible struct{}

func (ResponseCompatible) Fail() error {
	return nil
}
func (ResponseCompatible) RawData() []byte {
	return []byte{}
}

func TestSandbox(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Erro ao reservar porta: %v", err)
	}
	addr := ln.Addr().String()
	ln.Close()

	go func() {
		srv := server.Server{
			ListenAddress:  addr,
			MaxConnections: 50,
			MessageMaxSize: 1024 * 10,
			RequestHandleCallback: func(server.Request) server.Response {
				return ResponseCompatible{}
			},
		}
		if err := srv.StartServing(); err != nil {
			t.Logf("Erro ao servir: %v", err)
		}
	}()

	var conn net.Conn
	for range 20 {
		conn, err = net.Dial("tcp", addr)
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("Erro ao conectar ao servidor: %v", err)
	}
	defer conn.Close()

	if _, err := conn.Write(append([]byte{32, 8, 5, 1, 1, 1, 1, 0, 2, 0, 0, 0, 1, 0, 0}, "Eu gosto de batata"...)); err != nil {
		t.Fatalf("Erro ao escrever na conexão: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
}
