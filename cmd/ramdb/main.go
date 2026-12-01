package main

import (
	//"fmt"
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

type CustomResponse struct{}

func (CustomResponse) Fail() error {
	return nil
}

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

/*
	fmt.Println("teste")

	// 2. Simulamos uma requisição que acabou de sair do TCP
	req1 := server.Request{RequestBody: []byte("SET chave secreta")}
	resp1 := cmdHandler.Handle(req1)
	fmt.Printf("Comando SET: %+v\n", resp1)

	// 3. Simulamos a busca dessa mesma chave
	req2 := server.Request{RequestBody: []byte("GET chave")}
	resp2 := cmdHandler.Handle(req2)
	fmt.Printf("Comando GET: %+v\n", resp2)

	// 4. Simulamos um erro
	req3 := server.Request{RequestBody: []byte("GET nao_existe")}
	resp3 := cmdHandler.Handle(req3)
	fmt.Printf("Comando GET (Erro): %+v\n", resp3)
*/

/*
	comandosSimulados := []string{
		"SET linguagem go",
		"GET linguagem",
		"DEL linguagem",
		"GET linguagem", //deve retornar erro
	}

	fmt.Println("teste AOF")
	for _, payload := range comandosSimulados {
		req := server.Request{
			RequestBody: []byte(payload),
		}

		resp := cmdHandler.Handle(req)

		//valida o retorno do handler
		if err := resp.Fail(); err != nil {
			fmt.Printf("Comando: %-20s -> ERRO: %v\n", payload, err)
		} else {
			if strResp, ok := resp.(handler.StringResponse); ok {
				fmt.Printf("Comando: %-20s -> RESPOSTA: %s\n", payload, strResp.Data)
			}
		}
	}
*/
