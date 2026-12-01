package client

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
)

// Tamanho máximo aceito para o corpo de uma resposta, para não alocar um
// buffer gigante se a header vier corrompida.
const maxResponseSize = 16 << 20

// Client mantém uma única conexão aberta com o servidor e a reutiliza entre
// requests. Não é seguro para uso concorrente: use um Client por goroutine.
type Client struct {
	id_counter    uint32
	serverAddress string
	conn          net.Conn
	reader        *bufio.Reader
}

// New cria um Client para o endereço informado. A conexão só é aberta na
// primeira requisição.
//
// Parâmetros:
//   - server_address: endereço TCP do servidor (ex: ":8000").
//
// Retorno:
//   - Client: cliente pronto para uso.
//
// Fluxo de chamadas:
//   - Chamada por: main (cmd/ramdb-cli), worker (cmd/ramdb-spam)
func New(server_address string) Client {
	return Client{
		serverAddress: server_address,
	}
}

// Get busca o valor de uma chave.
//
// Parâmetros:
//   - key: chave buscada.
//
// Retorno:
//   - []byte: valor armazenado.
//   - error: erro de rede ou "Falha na requisição: ..." se o servidor respondeu com erro (ex: chave inexistente).
//
// Fluxo de chamadas:
//   - Chama: (*Client).send
func (client *Client) Get(key string) ([]byte, error) {
	return client.send([]byte("GET " + key))
}

// Del remove uma chave. O servidor responde OK mesmo se a chave não existir.
//
// Parâmetros:
//   - key: chave a remover.
//
// Retorno:
//   - error: nil se o servidor respondeu OK.
//
// Fluxo de chamadas:
//   - Chama: (*Client).send, expectOK
func (client *Client) Del(key string) error {
	return expectOK(client.send([]byte("DEL " + key)))
}

// Put grava o valor de uma chave (comando SET).
//
// Parâmetros:
//   - key: chave a gravar; não pode conter espaços, pois o servidor separa os argumentos por espaço.
//   - val: valor a gravar; pode conter espaços.
//
// Retorno:
//   - error: nil se o servidor respondeu OK.
//
// Fluxo de chamadas:
//   - Chama: (*Client).send, expectOK
func (client *Client) Put(key string, val []byte) error {
	body := append([]byte("SET "+key+" "), val...)
	return expectOK(client.send(body))
}

// Close fecha a conexão com o servidor, se houver uma aberta. O Client pode
// continuar sendo usado: o próximo request abre uma conexão nova.
func (client *Client) Close() error {
	if client.conn == nil {
		return nil
	}
	err := client.conn.Close()
	client.conn = nil
	client.reader = nil
	return err
}

// Monta a mensagem no formato do protocolo (padding + tamanho + id + corpo),
// envia ao servidor e retorna o corpo da resposta.
func (client *Client) send(body []byte) ([]byte, error) {
	client.id_counter += 1
	if client.id_counter == 0 { // id 0 é reservado para mensagens do servidor (ex: "full")
		client.id_counter = 1
	}
	request_id := client.id_counter
	request := []byte{1, 1, 1, 1}
	request = binary.LittleEndian.AppendUint32(request, uint32(len(body)))
	request = binary.LittleEndian.AppendUint32(request, request_id)
	request = append(request, body...)

	// O servidor fecha conexões ociosas (deadline de leitura), então uma
	// conexão reaproveitada pode estar morta: nesse caso tenta uma vez numa
	// conexão nova.
	reused := client.conn != nil
	response, retryable, err := client.roundTrip(request, request_id)
	if err != nil && retryable && reused {
		response, _, err = client.roundTrip(request, request_id)
	}
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(response, []byte("ERRO: ")) {
		return nil, fmt.Errorf("Falha na requisição: %s", response[len("ERRO: "):])
	}
	return response, nil
}

// roundTrip envia um request e lê a resposta correspondente, abrindo a
// conexão se necessário. Em qualquer erro a conexão é descartada. retryable
// indica falha de rede, que vale a pena tentar de novo numa conexão nova.
func (client *Client) roundTrip(request []byte, request_id uint32) (response []byte, retryable bool, err error) {
	if client.conn == nil {
		conn, err := net.Dial("tcp", client.serverAddress)
		if err != nil {
			return nil, false, fmt.Errorf("Erro de conexão: %s", err.Error())
		}
		client.conn = conn
		client.reader = bufio.NewReader(conn)
	}

	if _, err := client.conn.Write(request); err != nil {
		client.Close()
		return nil, true, fmt.Errorf("Erro de escrita: %s", err.Error())
	}

	response_id, response, err := readFrame(client.reader)
	if err != nil {
		client.Close()
		return nil, true, fmt.Errorf("Erro de leitura: %s", err.Error())
	}
	if response_id == 0 && bytes_eq(response, []byte("full")) {
		client.Close() // o servidor fecha a conexão depois de recusar
		return nil, false, fmt.Errorf("Falha na requisição: servidor sem conexões disponíveis")
	}
	if response_id != request_id {
		client.Close()
		return nil, false, fmt.Errorf("Erro de leitura: resposta com id %d, esperado %d", response_id, request_id)
	}
	return response, false, nil
}

// readFrame lê uma resposta no mesmo formato das requisições:
// padding [0x1 x4] + tamanho do corpo (uint32 LE) + id (uint32 LE) + corpo.
func readFrame(reader *bufio.Reader) (uint32, []byte, error) {
	header := make([]byte, 12)
	if _, err := io.ReadFull(reader, header); err != nil {
		return 0, nil, err
	}
	if !bytes_eq(header[:4], []byte{1, 1, 1, 1}) {
		return 0, nil, fmt.Errorf("header de resposta inválida")
	}
	size := binary.LittleEndian.Uint32(header[4:8])
	if size > maxResponseSize {
		return 0, nil, fmt.Errorf("resposta grande demais (%d bytes)", size)
	}
	response_id := binary.LittleEndian.Uint32(header[8:12])
	body := make([]byte, size)
	if _, err := io.ReadFull(reader, body); err != nil {
		return 0, nil, err
	}
	return response_id, body, nil
}

// expectOK converte a resposta de SET e DEL em erro: qualquer resposta diferente
// de "OK" vira "Falha na requisição: <resposta>".
//
// Parâmetros:
//   - response: corpo da resposta.
//   - err: erro devolvido por send, repassado se não for nil.
//
// Retorno:
//   - error: nil se a resposta for exatamente "OK".
//
// Fluxo de chamadas:
//   - Chamada por: (*Client).Put, (*Client).Del
func expectOK(response []byte, err error) error {
	if err != nil {
		return err
	}
	if !bytes_eq(response, []byte("OK")) {
		return fmt.Errorf("Falha na requisição: %s", response)
	}
	return nil
}

// bytes_eq diz se dois slices têm o mesmo tamanho e os mesmos bytes
// (equivalente a bytes.Equal).
//
// Fluxo de chamadas:
//   - Chamada por: (*Client).roundTrip, readFrame, expectOK
func bytes_eq(a []byte, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
