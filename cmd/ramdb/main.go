package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"ramdb/aof"
	"ramdb/benchmarks"
	"ramdb/db"
	"ramdb/handler"
	"ramdb/server"
)

// newEngine cria o motor de armazenamento escolhido pela flag -engine.
func newEngine(name string) (db.DBEngine, func(), error) {
	switch name {
	case "lsm":
		return db.NewInMemEngine(), func() {}, nil
	case "pure":
		return db.NewPureMemEngine(), func() {}, nil
	case "sqlite":
		e, err := db.NewInDiskEngine("database.sqlite")
		if err != nil {
			return nil, nil, err
		}
		return e, func() { e.Close() }, nil
	default:
		return nil, nil, fmt.Errorf("engine desconhecida %q (use lsm, pure ou sqlite)", name)
	}
}

// run_server monta e inicia o servidor: cria o motor de armazenamento, o AOF, o
// handler de comandos e o serviço de métricas, e então chama StartServing, que só
// retorna em caso de erro.
//
// Parâmetros:
//   - addr: endereço TCP em que o servidor escuta.
//   - benchmark_output: arquivo onde as métricas são gravadas.
//   - engine: nome do motor (lsm, pure ou sqlite).
//   - workers: número de goroutines que atendem conexões.
//
// Fluxo de chamadas:
//   - Chamada por: main
//   - Chama: newEngine, aof.NewAOF, handler.New, benchmarks.NewBenchmarkService, (*BenchmarkService).Run, (*Server).StartServing
func run_server(addr string, benchmark_output string, engine string, workers int) {
	engineDB, closeEngine, err := newEngine(engine)
	if err != nil {
		log.Fatal("Erro ao iniciar engine: ", err)
	}
	defer closeEngine()
	log.Printf("Usando engine %s, escutando em %s", engine, addr)

	persistencia, err := aof.NewAOF("database.aof")
	if err != nil {
		log.Fatal("Erro ao iniciar AOF:", err)
	}
	defer persistencia.Close()

	cmdHandler := handler.New(engineDB, persistencia)

	bench, err := benchmarks.NewBenchmarkService(benchmark_output)
	if err != nil {
		log.Fatalf("Erro na criação de NewBenchmarkService: %v", err)
	}
	go bench.Run()

	serv := server.Server{
		ListenAddress:         addr,
		MaxConnections:        workers,
		MessageMaxSize:        4096,
		RequestHandleCallback: cmdHandler.Handle,
		BenchmarkClient:       bench.GetBenchmarkClient(),
	}
	err = serv.StartServing()
	if err != nil {
		log.Printf("Erro não tratado no servidor: %v", err)
		os.Exit(1)
	}
}

// main lê e valida as flags (-addr, -port, -engine, -benchmark-output e -workers)
// e inicia o servidor. Se -port for informada, ela substitui -addr.
//
// Fluxo de chamadas:
//   - Chama: run_server
func main() {
	addr := flag.String("addr", ":8000", "endereço em que o servidor escuta")
	port := flag.Int("port", 0, "porta em que o servidor escuta em todas as interfaces; se informada, substitui -addr")
	engine := flag.String("engine", "lsm", "motor de armazenamento: lsm (InMemEngine), pure (PureMemEngine) ou sqlite (InDiskEngine)")
	benchmark_output := flag.String("benchmark-output", "benchmark.log", "arquivo onde as métricas de benchmark são escritas")
	workers := flag.Int("workers", 100, "goroutines que atendem conexões; é o máximo de clientes conectados ao mesmo tempo")
	flag.Parse()
	if *workers < 1 {
		log.Fatalf("-workers precisa ser >= 1: %d", *workers)
	}
	if *port != 0 {
		if *port < 1 || *port > 65535 {
			log.Fatalf("-port inválida: %d", *port)
		}
		*addr = fmt.Sprintf(":%d", *port)
	}
	run_server(*addr, *benchmark_output, *engine, *workers)
}
