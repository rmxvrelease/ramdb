package benchmarks

import (
	"bufio"
	"bytes"
	"fmt"
	"log"
	"os"
	"sync/atomic"
	"time"
)

// Códigos dos comandos. Só o código vai para o canal, não o corpo do request,
// para que cada report ocupe um tamanho fixo e pequeno.
const (
	CmdUnknown uint8 = iota
	CmdSet
	CmdGet
	CmdDel
)

// commandNames traduz o código de comando (CmdSet, CmdGet, ...) para o nome
// gravado nas linhas REQ do log.
var commandNames = [...]string{
	CmdUnknown: "UNKNOWN",
	CmdSet:     "SET",
	CmdGet:     "GET",
	CmdDel:     "DEL",
}

// commandCode identifica o comando pela primeira palavra do corpo da requisição,
// sem diferenciar maiúsculas de minúsculas.
//
// Parâmetros:
//   - body: corpo da requisição (ex: "GET chave").
//
// Retorno:
//   - uint8: CmdSet, CmdGet, CmdDel ou CmdUnknown.
//
// Fluxo de chamadas:
//   - Chamada por: (*BenchmarkClient).ReportRequest
func commandCode(body []byte) uint8 {
	name, _, _ := bytes.Cut(bytes.TrimSpace(body), []byte(" "))
	switch {
	case bytes.EqualFold(name, []byte("SET")):
		return CmdSet
	case bytes.EqualFold(name, []byte("GET")):
		return CmdGet
	case bytes.EqualFold(name, []byte("DEL")):
		return CmdDel
	default:
		return CmdUnknown
	}
}

// commandReport é o registro de uma requisição atendida: qual comando era e
// quando foi recebida e respondida.
type commandReport struct {
	command   uint8
	received  time.Time
	responded time.Time
}

// BenchmarkClient é o lado do servidor que envia relatórios de requisição ao
// BenchmarkService. Pode ser usado por várias goroutines ao mesmo tempo, e um
// ponteiro nil é válido: nesse caso os relatórios são ignorados.
type BenchmarkClient struct {
	reqReportChan chan commandReport
	dropped       *atomic.Int64
}

// ReportRequest envia ao BenchmarkService o relatório de uma requisição atendida.
//
// O envio não bloqueia: se o canal estiver cheio, o relatório é descartado e
// contado em dropped, para que as métricas nunca atrasem as respostas.
//
// Parâmetros:
//   - body: corpo da requisição, usado para identificar o comando.
//   - received: momento em que a requisição terminou de ser lida.
//   - responded: momento em que a resposta terminou de ser escrita.
//
// Fluxo de chamadas:
//   - Chamada por: (*Server).handleConnection (server/server.go)
//   - Chama: commandCode
func (self *BenchmarkClient) ReportRequest(body []byte, received, responded time.Time) {
	if self == nil {
		return
	}
	report := commandReport{
		command:   commandCode(body),
		received:  received,
		responded: responded,
	}
	select {
	case self.reqReportChan <- report:
	default:
		self.dropped.Add(1)
	}
}

// BenchmarkService recebe os relatórios das requisições e os grava no arquivo de
// log de métricas (benchmark.log), que é lido pelo ramdb-top.
type BenchmarkService struct {
	reqReportChan chan commandReport
	dropped       *atomic.Int64
	output_file   *os.File
}

// NewBenchmarkService abre (ou cria) o arquivo de métricas em modo append e
// prepara o canal de relatórios (65536 posições).
//
// Parâmetros:
//   - output_path: caminho do arquivo de log de métricas.
//
// Retorno:
//   - BenchmarkService: serviço pronto para Run.
//   - error: erro de abertura do arquivo, se houver.
//
// Fluxo de chamadas:
//   - Chamada por: run_server (cmd/ramdb/main.go)
func NewBenchmarkService(output_path string) (BenchmarkService, error) {
	file, err := os.OpenFile(output_path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	return BenchmarkService{
		reqReportChan: make(chan commandReport, 65536),
		dropped:       &atomic.Int64{},
		output_file:   file,
	}, err
}

// GetBenchmarkClient devolve um BenchmarkClient ligado ao canal deste serviço.
//
// Retorno:
//   - *BenchmarkClient: cliente para ser passado ao server.Server.
//
// Fluxo de chamadas:
//   - Chamada por: run_server (cmd/ramdb/main.go)
func (self BenchmarkService) GetBenchmarkClient() *BenchmarkClient {
	return &BenchmarkClient{
		reqReportChan: self.reqReportChan,
		dropped:       self.dropped,
	}
}

// Run consome os relatórios e escreve o log de métricas. Roda para sempre e deve
// ser iniciado como goroutine.
//
// Linhas gravadas:
//   - REQ | recebido_µs | respondido_µs | latência_µs | COMANDO, uma por requisição.
//   - SEC_AVG | segundo | requisições | latência_média_µs, uma por segundo com requisições.
//   - DROPPED | segundo | quantidade, quando relatórios foram descartados.
//
// A escrita passa por um buffer de 64 KB, esvaziado a cada segundo.
//
// Fluxo de chamadas:
//   - Iniciada por: run_server (cmd/ramdb/main.go), como goroutine
func (self *BenchmarkService) Run() {

	type secondBucket struct {
		sec                       int64
		request_count             int64
		acc_response_delay_micros int64
	}

	// Escritas vão para um buffer em memória e só chegam ao arquivo quando ele
	// enche ou a cada tick, evitando uma syscall por request.
	out := bufio.NewWriterSize(self.output_file, 64*1024)
	write_line := func(format string, args ...any) {
		if _, err := fmt.Fprintf(out, format, args...); err != nil {
			log.Printf("falha ao escrever nos logs: %v", err)
		}
	}

	// Só existe o bucket do segundo atual. Reports de um segundo que já passou
	// entram no bucket atual mesmo assim: a imprecisão é aceitável aqui.
	curr := secondBucket{}
	flush := func() {
		if curr.request_count > 0 {
			write_line("SEC_AVG | %d | %d | %d\n", curr.sec, curr.request_count, curr.acc_response_delay_micros/curr.request_count)
		}
		curr = secondBucket{}
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case now := <-ticker.C:
			if curr.sec < now.Unix() {
				flush()
			}
			if dropped := self.dropped.Swap(0); dropped > 0 {
				write_line("DROPPED | %d | %d\n", now.Unix(), dropped)
			}
			if err := out.Flush(); err != nil {
				log.Printf("falha ao escrever nos logs: %v", err)
			}
		case report := <-self.reqReportChan:
			// Sub usa o relógio monotônico, imune a ajustes do relógio de parede.
			delay_micros := report.responded.Sub(report.received).Microseconds()
			write_line("REQ | %d | %d | %d | %s\n",
				report.received.UnixMicro(), report.responded.UnixMicro(), delay_micros, commandNames[report.command])

			if sec := report.received.Unix(); sec > curr.sec {
				flush()
				curr.sec = sec
			}
			curr.request_count += 1
			curr.acc_response_delay_micros += delay_micros
		}
	}
}
