// ramdb-cli é um shell interativo para mandar comandos individuais ao servidor.
// Cada resposta mostra o tempo de ida e volta do request.
//
// Uso: go run ./cmd/ramdb-cli [-addr :8000]
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"ramdb/client"
	"strings"
	"time"
)

// help é o texto mostrado pelo comando help do cliente interativo.
const help = `comandos:
  SET <chave> <valor>   grava o valor (pode conter espaços)
  GET <chave>           lê o valor
  DEL <chave>           apaga a chave
  help                  mostra esta ajuda
  exit                  sai (Ctrl+D também)`

// main abre o cliente interativo: lê comandos da entrada padrão (SET, GET, DEL,
// help, exit), envia cada um ao servidor por um client.Client e imprime a
// resposta junto com o tempo de ida e volta. Termina com exit, quit ou Ctrl+D.
func main() {
	addr := flag.String("addr", ":8000", "endereço do servidor")
	flag.Parse()

	c := client.New(*addr)
	fmt.Printf("ramdb-cli → %s (digite help para ver os comandos)\n", *addr)

	in := bufio.NewScanner(os.Stdin)
	for {
		fmt.Print("ramdb> ")
		if !in.Scan() { // Ctrl+D ou fim da entrada
			fmt.Println()
			return
		}
		line := strings.TrimSpace(in.Text())
		if line == "" {
			continue
		}

		// "SET chave valor com espaços" → cmd="SET", key="chave", value="valor com espaços"
		cmd, rest, _ := strings.Cut(line, " ")
		key, value, _ := strings.Cut(strings.TrimSpace(rest), " ")
		value = strings.TrimSpace(value)

		var out string
		var err error
		begin := time.Now()
		switch strings.ToUpper(cmd) {
		case "SET":
			if key == "" || value == "" {
				fmt.Println("uso: SET <chave> <valor>")
				continue
			}
			err = c.Put(key, []byte(value))
			out = "OK"
		case "GET":
			if key == "" || value != "" {
				fmt.Println("uso: GET <chave>")
				continue
			}
			var v []byte
			v, err = c.Get(key)
			out = string(v)
		case "DEL":
			if key == "" || value != "" {
				fmt.Println("uso: DEL <chave>")
				continue
			}
			err = c.Del(key)
			out = "OK"
		case "HELP":
			fmt.Println(help)
			continue
		case "EXIT", "QUIT":
			return
		default:
			fmt.Printf("comando desconhecido: %s (digite help)\n", cmd)
			continue
		}

		elapsed := time.Since(begin).Round(time.Microsecond)
		if err != nil {
			fmt.Printf("erro: %v  (%s)\n", err, elapsed)
		} else {
			fmt.Printf("%s  (%s)\n", out, elapsed)
		}
	}
}
