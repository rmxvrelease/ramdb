package aof

import (
	"log"
	"os"
	"sync"
	"time"
)

// AOF (Append-Only File) registra em disco, em ordem, os comandos de escrita
// aceitos pelo servidor (SET e DEL).
//
// As gravações não bloqueiam quem chama: Append coloca o comando em um canal com
// buffer e uma goroutine (worker) escreve no arquivo e faz fsync a cada segundo.
type AOF struct {
	file *os.File
	ch   chan []byte
	wg   sync.WaitGroup
}

// NewAOF abre (ou cria) o arquivo de log em modo append e inicia a goroutine de
// gravação.
//
// Parâmetros:
//   - path: caminho do arquivo AOF (o servidor usa "database.aof").
//
// Retorno:
//   - *AOF: instância pronta para receber comandos via Append.
//   - error: erro de abertura do arquivo, se houver.
//
// Fluxo de chamadas:
//   - Chamada por: run_server (cmd/ramdb/main.go)
//   - Chama: (*AOF).worker (como goroutine)
func NewAOF(path string) (*AOF, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0667)
	if err != nil {
		return nil, err
	}

	aof := &AOF{
		file: f,
		ch:   make(chan []byte, 1024),
	}

	aof.wg.Add(1)
	go aof.worker() // inicia goroutine de gravação em background

	return aof, nil
}

// worker é a goroutine que consome o canal de comandos e os grava no arquivo.
//
// A cada segundo chama Sync para forçar os dados ao disco, limitando a perda em
// caso de queda a cerca de 1 segundo de escritas. Quando o canal é fechado por
// Close, faz um último Sync e termina.
//
// Fluxo de chamadas:
//   - Iniciada por: NewAOF
func (a *AOF) worker() {
	defer a.wg.Done()

	// sincroniza arquivo com o disco a cada segundo
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case cmd, ok := <-a.ch:
			if !ok {
				a.file.Sync()
				return
			}

			_, err := a.file.Write(cmd)
			if err != nil {
				log.Println("Erro ao gravar no AOF:", err)
			}
		case <-ticker.C:
			a.file.Sync()
		}
	}
}

// Append enfileira um comando para gravação no log, acrescentando '\n' ao final.
//
// O comando é copiado antes de ir para o canal, então quem chama pode reutilizar
// o slice. Se o canal (1024 posições) estiver cheio, Append bloqueia até o worker
// liberar espaço.
//
// Parâmetros:
//   - cmd: corpo do comando, como recebido pelo servidor (ex: "SET chave valor").
//
// Fluxo de chamadas:
//   - Chamada por: (*CommandHandler).Handle (handler/handler.go)
func (a *AOF) Append(cmd []byte) {

	buf := make([]byte, len(cmd)+1)
	copy(buf, cmd)
	buf[len(cmd)] = '\n'

	a.ch <- buf
}

// Close fecha o canal, espera o worker gravar os comandos pendentes e fazer o
// último Sync, e então fecha o arquivo. Não chame Append depois de Close.
//
// Fluxo de chamadas:
//   - Chamada por: run_server (cmd/ramdb/main.go), via defer
func (a *AOF) Close() {
	close(a.ch)
	a.wg.Wait()
	a.file.Close()
}

// ReadFile volta a posição de leitura do arquivo para o início e devolve o
// *os.File para que o conteúdo do log possa ser lido.
//
// As escritas continuam indo para o fim do arquivo (modo append). A leitura não é
// sincronizada com o worker, então comandos ainda na fila podem não aparecer.
//
// Retorno:
//   - *os.File: o arquivo do log, posicionado no byte 0.
//
// Fluxo de chamadas:
//   - Chamada por: testes (aof_test.go); o servidor ainda não relê o AOF ao iniciar.
func (a *AOF) ReadFile() *os.File {
	// manda o ponteiro do arquivo pra posição 0
	a.file.Seek(0, 0)
	return a.file
}
