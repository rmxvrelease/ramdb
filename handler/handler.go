package handler

import (
	"bytes"
	"fmt"

	"ramdb/aof"
	"ramdb/db"
	"ramdb/server"
)

// ByteResponse é a resposta devolvida pelo CommandHandler e implementa
// server.Response: Data é o corpo em caso de sucesso, Error o motivo da falha.
type ByteResponse struct {
	Data  []byte
	Error error
}

// Fail devolve o erro da resposta, ou nil se ela foi bem-sucedida.
func (r ByteResponse) Fail() error {
	return r.Error
}

// RawData devolve o corpo da resposta bem-sucedida.
func (r ByteResponse) RawData() []byte {
	return r.Data
}

// CommandHandler interpreta os comandos recebidos pelo servidor e os aplica ao
// motor de armazenamento, registrando as escritas no AOF.
type CommandHandler struct {
	db  db.DBEngine
	aof *aof.AOF
}

// New cria um CommandHandler.
//
// Parâmetros:
//   - db: motor de armazenamento que recebe os comandos.
//   - a: log de escritas; pode ser nil para não registrar nada.
//
// Retorno:
//   - *CommandHandler: handler cujo método Handle é passado ao server.Server.
//
// Fluxo de chamadas:
//   - Chamada por: run_server (cmd/ramdb/main.go)
func New(db db.DBEngine, a *aof.AOF) *CommandHandler {
	return &CommandHandler{
		db:  db,
		aof: a,
	}
}

// Handle executa um comando e devolve a resposta.
//
// O corpo é dividido por espaços; o nome do comando não diferencia maiúsculas de
// minúsculas. Comandos aceitos:
//   - SET <chave> <valor>: grava o valor (que pode conter espaços) e responde OK.
//   - GET <chave>: responde o valor, ou erro se a chave não existir.
//   - DEL <chave>: remove a chave e responde OK, mesmo se ela não existia.
//
// SET e DEL bem-sucedidos são registrados no AOF. Comandos vazios, desconhecidos
// ou com argumentos faltando viram resposta de erro.
//
// Parâmetros:
//   - r: requisição decodificada pelo servidor.
//
// Retorno:
//   - server.Response: um ByteResponse com o resultado ou o erro.
//
// Fluxo de chamadas:
//   - Chamada por: (*Server).handleConnection (server/server.go), como RequestHandleCallback
//   - Chama: db.DBEngine (Put, Get, Delete), (*AOF).Append
func (h *CommandHandler) Handle(r server.Request) server.Response {
	payload := bytes.TrimSpace(r.RequestBody)
	args := bytes.Split(payload, []byte(" "))

	if len(args) == 0 || len(args[0]) == 0 {
		return ByteResponse{Error: fmt.Errorf("comando vazio")}
	}

	comando := bytes.ToUpper(args[0])

	switch string(comando) {
	case "SET":
		if len(args) < 3 {
			return ByteResponse{Error: fmt.Errorf("uso correto: SET <chave> <valor>")}
		}
		chave := args[1]
		valor := bytes.Join(args[2:], []byte(" "))
		err := h.db.Put(chave, valor)
		if err != nil {
			return ByteResponse{Error: err}
		}

		if h.aof != nil {

			h.aof.Append(payload)
		}
		return ByteResponse{Data: []byte("OK")}

	case "GET":
		if len(args) < 2 {
			return ByteResponse{Error: fmt.Errorf("uso correto: GET <chave>")}
		}
		chave := args[1]
		valor, err := h.db.Get(chave)
		if err != nil {
			return ByteResponse{Error: err}
		}
		return ByteResponse{Data: valor}

	case "DEL":
		if len(args) < 2 {
			return ByteResponse{Error: fmt.Errorf("uso correto: DEL <chave>")}
		}
		chave := args[1]
		h.db.Delete(chave)

		if h.aof != nil {

			h.aof.Append(payload)
		}
		return ByteResponse{Data: []byte("OK")}

	default:
		return ByteResponse{Error: fmt.Errorf("comando desconhecido: %s", string(comando))}
	}
}
