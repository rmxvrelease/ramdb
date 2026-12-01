# RamDB (sistema de armazenamento de dados em memória primária)

## Protocolo de Comunicação com o Servidor:

### Anatomia da mensagem:
O servidor da DB escuta em uma porta TCP. As mensagens enviadas para o servidor devem apresentar o seguinte formato:

- Padding: bytes [0:4] ~ [0x1, 0x1, 0x1, 0x1]:
  Os primeiros quatro bytes da mensagem consistem em uma sequência de quatro bytes com valor 0x1. Servem para identificar o começo da mensagem.
- Message Size: bytes [4:8]:
  Informam o tamanho do corpo da mensagem (somente o corpo). Esses bytes são decodificados no formato little endian como um uint32.
- Message Id: bytes [8:12]:
  Quatro bytes que servem como identificador único da requisição. Na resposta do servidor ao cliente esse mesmo valor é enviado na header.
- Body: bytes [12:]:
  O restante dos bytes constituem o corpo/conteúdo da mensagem propriamente dita. Esses bytes são decodificados no formato UTF-8.

---

## Automação e Uso Multiplataforma (Linux e Windows)

### Usando o `Makefile`

No Linux, macOS ou Windows (via MSYS2/Git Bash ou `mingw32-make`), utilize os alvos padronizados abaixo:

| Comando | Descrição |
| --- | --- |
| `make build` | Compila `ramdb`, `ramdb-cli`, `ramdb-top` e `ramdb-spam` em `./bin/` com `CGO_ENABLED=0`. |
| `make run` | Inicia o servidor `ramdb` (padrão: `-addr :8000 -engine lsm -benchmark-output benchmark.log`). |
| `make cli` | Abre o cliente interativo `ramdb-cli` conectado a `ADDR` (padrão `:8000`). |
| `make top` | Inicia o monitor em tempo real `ramdb-top` lendo `BENCH_LOG` (padrão `benchmark.log`). |
| `make spam` | Executa o gerador de carga `ramdb-spam` (padrão: `-keys 50000 -c 50 -set 10 -get 90 -del 0 -d 0`). |
| `make fill` | Popula o banco com cargas de escrita (`100% SET` por `20s`), equivalente ao `fill-database.sh`. |
| `make test` | Executa todos os testes com `go test -v ./...`. |
| `make test-race` | Executa todos os testes com `go test -race ./...` (requer CGO e compilador C). |
| `make bench` | Executa os benchmarks em `./db/...` e `./benchmarks/...`. |
| `make clean` | Remove `./bin/`, arquivos `*.aof`, `*.sst`, `*.log` e `sstable_*.data`. |

Variáveis podem ser sobrescritas diretamente na linha de comando:

```sh
make run ENGINE=pure PORT=8001
make cli PORT=8001
make spam PORT=8001 SPAM_D=10s
```

> **Nota sobre CGO e SQLite:** `make build` compila os binários com `CGO_ENABLED=0` para garantir portabilidade e evitar erros de compilação cruzada no Windows. Os motores `lsm` e `pure` funcionam normalmente sem CGO; o motor `-engine sqlite` utiliza `github.com/mattn/go-sqlite3` e requer CGO habilitado (ex.: rodando via `go run ./cmd/ramdb -engine sqlite` com `gcc` disponível).

### Equivalentes diretos com `go` (sem `make` no Windows)

Se você estiver no PowerShell ou CMD do Windows sem `make` instalado:

**Compilar todos os binários para `./bin/`:**

```powershell
$env:CGO_ENABLED = "0"
go build -o ./bin/ ./cmd/ramdb ./cmd/ramdb-cli ./cmd/ramdb-top ./cmd/ramdb-spam
Remove-Item Env:CGO_ENABLED
```

**Executar servidor, cliente, monitor e gerador de carga:**

```powershell
# Servidor (engines: lsm, pure, sqlite)
go run ./cmd/ramdb -addr :8000 -engine lsm -benchmark-output benchmark.log

# Cliente interativo
go run ./cmd/ramdb-cli -addr :8000

# Monitor em tempo real
go run ./cmd/ramdb-top -i benchmark.log

# Carga mista (90% GET / 10% SET)
go run ./cmd/ramdb-spam -addr :8000 -keys 50000 -c 50 -set 10 -get 90 -del 0 -d 0

# Carga de preenchimento (100% SET por 20s)
go run ./cmd/ramdb-spam -addr :8000 -keys 50000 -c 50 -set 100 -get 0 -del 0 -d 20s
```

**Executar testes, race detector, benchmarks e limpeza:**

```powershell
# Testes
go test -v ./...

# Testes com detector de race conditions (requer gcc no PATH)
go test -race ./...

# Benchmarks
go test -run '^$' -bench . -benchmem ./db/... ./benchmarks/...

# Limpeza de artefatos locais
Remove-Item -Recurse -Force -ErrorAction SilentlyContinue bin
Get-ChildItem -Recurse -File -Include *.aof,*.sst,*.log,sstable_*.data | Remove-Item -Force -ErrorAction SilentlyContinue
```
