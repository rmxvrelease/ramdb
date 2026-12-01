// ramdb-spam bombardeia o servidor com requests aleatórios (SET/GET/DEL) e
// mostra, a cada segundo, quantos foram enviados e a latência vista pelo
// cliente. Ctrl+C encerra e imprime o total.
//
// Uso: go run ./cmd/ramdb-spam [-addr :8000] [-c 10] [-d 10s] [-rate 0]
//
//	[-keys 1000] [-value-size 32] [-set 30] [-get 60] [-del 10]
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/signal"
	"ramdb/client"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Contadores compartilhados pelos workers. Cada segundo o loop principal faz
// Swap(0) para imprimir só o que aconteceu naquele segundo.
type counters struct {
	ok           atomic.Int64 // resposta de sucesso
	app_err      atomic.Int64 // o servidor respondeu com erro (ex: chave não existe)
	full         atomic.Int64 // servidor sem workers livres, conexão recusada
	net_err      atomic.Int64 // falha de conexão, escrita ou leitura
	acc_rt_micro atomic.Int64 // soma do round-trip de todos os requests
}

// totals é uma cópia dos contadores sem atomics, usada para imprimir e acumular
// os números de um intervalo.
type totals struct {
	ok, app_err, full, net_err, acc_rt_micro int64
}

// swap lê e zera todos os contadores, devolvendo o que foi contado desde a última
// chamada.
func (self *counters) swap() totals {
	return totals{
		ok:           self.ok.Swap(0),
		app_err:      self.app_err.Swap(0),
		full:         self.full.Swap(0),
		net_err:      self.net_err.Swap(0),
		acc_rt_micro: self.acc_rt_micro.Swap(0),
	}
}

// add soma os números de other aos de self.
func (self *totals) add(other totals) {
	self.ok += other.ok
	self.app_err += other.app_err
	self.full += other.full
	self.net_err += other.net_err
	self.acc_rt_micro += other.acc_rt_micro
}

// sent conta todos os requests enviados, com ou sem resposta.
func (self totals) sent() int64 {
	return self.ok + self.app_err + self.full + self.net_err
}

// answered conta só os requests que o servidor de fato processou e respondeu.
// "erro app" entra: é uma resposta válida (ex: GET de chave inexistente).
func (self totals) answered() int64 {
	return self.ok + self.app_err
}

// String formata os totais em uma linha, com a latência média calculada só sobre
// os requests respondidos.
func (self totals) String() string {
	avg := int64(0)
	if answered := self.answered(); answered > 0 {
		avg = self.acc_rt_micro / answered
	}
	return fmt.Sprintf("enviados %7d | ok %7d | erro app %6d | full %6d | erro rede %6d | rt médio (respondidos) %6d µs",
		self.sent(), self.ok, self.app_err, self.full, self.net_err, avg)
}

// config guarda as opções da linha de comando que os workers usam.
type config struct {
	addr       string
	keys       int
	value_size int
	set_weight int
	get_weight int
	del_weight int
}

// main lê as flags, inicia os workers (e, com -rate, o distribuidor de
// permissões) e imprime os números de cada segundo até o fim da duração ou
// Ctrl+C. No final, imprime o total e as taxas médias.
//
// Fluxo de chamadas:
//   - Chama: worker (como goroutines), (*counters).swap, (*totals).add, rateLabel, durationLabel
func main() {
	var cfg config
	flag.StringVar(&cfg.addr, "addr", ":8000", "endereço do servidor")
	concurrency := flag.Int("c", 10, "número de workers enviando requests em paralelo")
	duration := flag.Duration("d", 10*time.Second, "duração do teste (0 = até Ctrl+C)")
	rate := flag.Int("rate", 0, "limite total de requests por segundo (0 = sem limite)")
	flag.IntVar(&cfg.keys, "keys", 1000, "quantidade de chaves distintas usadas")
	flag.IntVar(&cfg.value_size, "value-size", 32, "tamanho em bytes dos valores do SET")
	flag.IntVar(&cfg.set_weight, "set", 30, "peso relativo de SET")
	flag.IntVar(&cfg.get_weight, "get", 60, "peso relativo de GET")
	flag.IntVar(&cfg.del_weight, "del", 10, "peso relativo de DEL")
	flag.Parse()
	if *concurrency < 1 || cfg.keys < 1 || cfg.value_size < 0 || *rate < 0 {
		log.Fatal("-c e -keys precisam ser >= 1; -value-size e -rate precisam ser >= 0")
	}
	if cfg.set_weight < 0 || cfg.get_weight < 0 || cfg.del_weight < 0 || cfg.set_weight+cfg.get_weight+cfg.del_weight == 0 {
		log.Fatal("os pesos -set, -get e -del precisam ser >= 0 e somar mais que 0")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *duration > 0 {
		ctx, stop = context.WithTimeout(ctx, *duration)
		defer stop()
	}

	// Com -rate, um ticker distribui permissões e cada request consome uma.
	// Sem -rate, o canal fica nil e os workers não esperam.
	var permits chan struct{}
	if *rate > 0 {
		permits = make(chan struct{})
		go func() {
			ticker := time.NewTicker(time.Second / time.Duration(*rate))
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					select {
					case permits <- struct{}{}:
					default: // todos os workers ocupados: o request é perdido
					}
				}
			}
		}()
	}

	var stats counters
	var wg sync.WaitGroup
	for i := range *concurrency {
		wg.Go(func() { worker(ctx, cfg, uint64(i), permits, &stats) })
	}

	fmt.Printf("ramdb-spam → %s | %d workers | rate %s | duração %s\n",
		cfg.addr, *concurrency, rateLabel(*rate), durationLabel(*duration))

	var total totals
	start := time.Now()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-ticker.C:
			sec := stats.swap()
			total.add(sec)
			fmt.Printf("%s  %s\n", time.Now().Format("15:04:05"), sec)
		}
	}

	wg.Wait()
	total.add(stats.swap())
	elapsed := time.Since(start)
	fmt.Printf("\ntotal em %s: %s | %.0f respondidos/s (%.0f enviados/s)\n",
		elapsed.Round(time.Millisecond), total,
		float64(total.answered())/elapsed.Seconds(), float64(total.sent())/elapsed.Seconds())
}

// worker envia requests em sequência até o contexto ser cancelado. Cada request
// usa uma chave aleatória entre key-0 e key-(keys-1) e um comando sorteado pelos
// pesos de SET, GET e DEL.
//
// O resultado é classificado pela mensagem de erro do client: sucesso, erro da
// aplicação (o servidor respondeu com erro), servidor cheio ou erro de rede.
//
// Parâmetros:
//   - ctx: contexto cancelado ao fim do teste.
//   - cfg: endereço, número de chaves, tamanho dos valores e pesos dos comandos.
//   - id: número do worker, usado como semente do gerador aleatório.
//   - permits: com -rate, cada request espera uma permissão deste canal; nil sem limite.
//   - stats: contadores compartilhados.
//
// Fluxo de chamadas:
//   - Chamada por: main (como goroutine)
//   - Chama: client.New, (*Client).Put, (*Client).Get, (*Client).Del
func worker(ctx context.Context, cfg config, id uint64, permits chan struct{}, stats *counters) {
	rng := rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), id))
	c := client.New(cfg.addr) // o client não é seguro para uso concorrente: um por worker
	defer c.Close()
	value := make([]byte, cfg.value_size)
	total_weight := cfg.set_weight + cfg.get_weight + cfg.del_weight

	for {
		if permits != nil {
			select {
			case <-ctx.Done():
				return
			case <-permits:
			}
		} else if ctx.Err() != nil {
			return
		}

		key := "key-" + strconv.Itoa(rng.IntN(cfg.keys))
		var err error
		begin := time.Now()
		switch pick := rng.IntN(total_weight); {
		case pick < cfg.set_weight:
			for i := range value {
				value[i] = 'a' + byte(rng.IntN(26))
			}
			err = c.Put(key, value)
		case pick < cfg.set_weight+cfg.get_weight:
			_, err = c.Get(key)
		default:
			err = c.Del(key)
		}
		rt := time.Since(begin).Microseconds()

		// O client só devolve erros como texto, então a classificação é pelo
		// prefixo da mensagem (ver client/client.go).
		switch {
		case err == nil:
			stats.ok.Add(1)
			stats.acc_rt_micro.Add(rt)
		case strings.Contains(err.Error(), "sem conexões disponíveis"):
			stats.full.Add(1)
		case strings.HasPrefix(err.Error(), "Falha na requisição"):
			stats.app_err.Add(1)
			stats.acc_rt_micro.Add(rt)
		default:
			stats.net_err.Add(1)
		}
	}
}

// rateLabel descreve o valor de -rate para o cabeçalho ("sem limite" ou "N/s").
func rateLabel(rate int) string {
	if rate == 0 {
		return "sem limite"
	}
	return strconv.Itoa(rate) + "/s"
}

// durationLabel descreve o valor de -d para o cabeçalho ("até Ctrl+C" ou a duração).
func durationLabel(d time.Duration) string {
	if d == 0 {
		return "até Ctrl+C"
	}
	return d.String()
}
