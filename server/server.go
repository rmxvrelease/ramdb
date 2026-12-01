package server

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"ramdb/benchmarks"
	"ramdb/constants"
	bfreader "ramdb/utils/buffered_reader"
	bufferedreader "ramdb/utils/buffered_reader"
	"time"
)

// Server é o servidor TCP do RamDB. Os campos são a configuração:
//   - ListenAddress: endereço em que escuta (ex: ":8000").
//   - MaxConnections: número de goroutines de atendimento, e portanto de clientes conectados ao mesmo tempo.
//   - MessageMaxSize: tamanho máximo aceito para o corpo de uma requisição.
//   - RequestHandleCallback: função que executa cada requisição.
//   - BenchmarkClient: destino dos relatórios de métricas; pode ser nil.
type Server struct {
	ListenAddress         string
	MaxConnections        int
	MessageMaxSize        int
	RequestHandleCallback func(Request) Response
	BenchmarkClient       *benchmarks.BenchmarkClient
}

// Request é uma requisição já decodificada: o id enviado pelo cliente, que volta
// na resposta, e o corpo com o comando.
type Request struct {
	RequestId   uint32
	RequestBody []byte
}

// Response é o resultado de uma requisição. Se Fail devolver um erro, o cliente
// recebe "ERRO: <mensagem>"; senão, recebe RawData.
type Response interface {
	Fail() error     // Indicates if  the request could be resolved correctly
	RawData() []byte // Eu gosto de batata
}

// encodeResponse transforma a resposta no corpo enviado ao cliente: RawData em
// caso de sucesso ou "ERRO: <mensagem>" em caso de falha.
//
// Fluxo de chamadas:
//   - Chamada por: (*Server).handleConnection
func encodeResponse(r Response) []byte {
	// Se a resposta falhou (ex: chave não encontrada), retornamos a string do erro
	err := r.Fail()
	if err != nil {
		return []byte("ERRO: " + r.Fail().Error())
	}
	// Caso contrário, retornamos o dado bruto (que já é []byte graças ao handler.go)
	return r.RawData()
}

// frameResponse monta a resposta no mesmo formato das requisições:
// padding [0x1 x4] + tamanho do corpo (uint32 LE) + id da requisição (uint32 LE) + corpo.
// Assim o cliente sabe onde a resposta termina e pode reutilizar a conexão.
// O id 0 é reservado para mensagens do próprio servidor (ex: "full").
func frameResponse(request_id uint32, body []byte) []byte {
	out := make([]byte, 0, 12+len(body))
	out = append(out, constants.SOH, constants.SOH, constants.SOH, constants.SOH)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(body)))
	out = binary.LittleEndian.AppendUint32(out, request_id)
	return append(out, body...)
}

// lê de byte a byte do buffer até encontrar a sequência [b01, b01, b01, b01]
func gotoMessageStart(reader *bfreader.BufferedReader[byte]) error {
	padding_count := 0
	char_buffer := []byte{0}
	for {
		_, err := reader.Read(char_buffer[:1])
		if err != nil {
			return err
		}
		if char_buffer[0] == constants.SOH {
			if padding_count == 3 {
				return nil
			}
			padding_count += 1
		} else {
			padding_count = 0
		}
	}
}

// parseRequest lê uma requisição completa do fluxo: procura o padding, lê o
// cabeçalho (tamanho e id) e então o corpo.
//
// Parâmetros:
//   - reader: leitor com buffer sobre a conexão.
//   - max_msg_length: tamanho máximo aceito para o corpo.
//
// Retorno:
//   - Request: requisição decodificada.
//   - error: erro de leitura (incluindo prazo esgotado e EOF), cabeçalho incompleto ou corpo maior que o limite.
//
// Fluxo de chamadas:
//   - Chamada por: (*Server).handleConnection
//   - Chama: gotoMessageStart, (*BufferedReader).ReadExact
func parseRequest(reader *bfreader.BufferedReader[byte], max_msg_length int) (Request, error) {
	err := gotoMessageStart(reader)
	if err != nil {
		return Request{}, err
	}
	char_buffer := make([]byte, 8)
	n, err := reader.ReadExact(char_buffer)
	if err != nil {
		return Request{}, err
	} else if n != 8 {
		return Request{}, fmt.Errorf("Não foi possível ler a header completa da mensagem.")
	}
	msg_length := binary.LittleEndian.Uint32(char_buffer[:4])
	if int(msg_length) > max_msg_length {
		return Request{}, fmt.Errorf("Message size limit exceeded.")
	}
	request_id := binary.LittleEndian.Uint32(char_buffer[4:])
	msg_body_buffer := make([]byte, msg_length)
	n, err = reader.ReadExact(msg_body_buffer)
	if err != nil {
		return Request{}, err
	} else {
		return Request{
			RequestId:   request_id,
			RequestBody: msg_body_buffer[:n],
		}, nil
	}
}

// handleConnection atende as requisições de uma conexão, uma de cada vez, até o
// cliente fechar a conexão ou ficar 3 segundos sem enviar nada.
//
// Para cada requisição: decodifica, chama RequestHandleCallback, envia a resposta
// com o mesmo id e reporta os tempos ao BenchmarkClient. Erros de decodificação
// ou de envio são registrados no log e a conexão continua.
//
// Parâmetros:
//   - conn: conexão aceita; é fechada ao final.
//
// Fluxo de chamadas:
//   - Chamada por: goroutines criadas em (*Server).initializeConnectionPool
//   - Chama: parseRequest, RequestHandleCallback, encodeResponse, frameResponse, (*BenchmarkClient).ReportRequest
func (serv *Server) handleConnection(conn net.Conn) {
	defer conn.Close()
	reader := bufferedreader.New(conn, 1024)
	for {
		conn.SetReadDeadline(time.Now().Add(time.Second * 3))
		decoded_request, err := parseRequest(&reader, serv.MessageMaxSize)
		recv_time := time.Now()
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
				break
			}
			log.Printf("Error decoding request: %s", err.Error())
			continue
		}
		response := frameResponse(decoded_request.RequestId, encodeResponse(serv.RequestHandleCallback(decoded_request)))
		n, err := conn.Write(response)
		resp_time := time.Now()
		if err != nil || n != len(response) {
			log.Printf("Error in sending response: %v.", err)
			continue
		}
		serv.BenchmarkClient.ReportRequest(decoded_request.RequestBody, recv_time, resp_time)
	}
}

// initializeConnectionPool inicia MaxConnections goroutines que esperam conexões
// num canal sem buffer e atendem uma de cada vez.
//
// Retorno:
//   - chan net.Conn: canal para entregar conexões aos workers. Um envio só é aceito se algum worker estiver livre.
//
// Fluxo de chamadas:
//   - Chamada por: (*Server).StartServing
//   - Chama: (*Server).handleConnection (nas goroutines)
func (serv *Server) initializeConnectionPool() chan net.Conn {
	connection_channel := make(chan net.Conn)
	for range serv.MaxConnections {
		go func() {
			for {
				serv.handleConnection(<-connection_channel)
			}
		}()
	}
	return connection_channel
}

// StartServing escuta em ListenAddress e entrega cada conexão aceita a um worker
// livre. Se todos estiverem ocupados, responde "full" com id 0 e fecha a conexão.
//
// Só retorna se não conseguir abrir a porta; erros de Accept são registrados no
// log e ignorados.
//
// Retorno:
//   - error: erro de net.Listen.
//
// Fluxo de chamadas:
//   - Chamada por: run_server (cmd/ramdb/main.go)
//   - Chama: (*Server).initializeConnectionPool, frameResponse
func (serv *Server) StartServing() error {
	listener, err := net.Listen("tcp", serv.ListenAddress)
	if err != nil {
		return err
	}
	defer listener.Close()
	conn_chan := serv.initializeConnectionPool()

	for {
		conn, err := listener.Accept()
		if err != nil {
			log.Printf("Error accepting to connection: %v.", err)
			continue
		}
		select {
		case conn_chan <- conn:
		default:
			conn.Write(frameResponse(0, []byte("full")))
			conn.Close()
		}

	}
}
